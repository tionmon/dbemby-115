package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"dbemby-115/internal/config"
	"dbemby-115/internal/drive"
	"dbemby-115/internal/media"
	"dbemby-115/internal/push"
	"dbemby-115/internal/server"
)

func main() {
	log.SetFlags(log.LstdFlags)
	cfg := config.Load()

	store, err := media.OpenStore(cfg.DBPath)
	if err != nil {
		log.Fatalf("open media store %s: %v", cfg.DBPath, err)
	}
	defer func() { _ = store.Close() }()

	client := drive.NewCookieClient(store, cfg.QPS, cfg.Burst)
	if cfg.Cookie != "" && !client.IsLoggedIn() {
		initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := client.ImportEnvCookie(initCtx, cfg.Cookie); err != nil {
			log.Printf("WARN DBEMBY_COOKIE import failed: %v", err)
		} else {
			log.Printf("Imported 115 session from DBEMBY_COOKIE environment variable")
		}
		initCancel()
	}
	resolver := media.NewResolver(store, client)
	queue := push.NewQueue(
		client,
		store,
		resolver,
		cfg.Root,
		cfg.MinSizeMB,
		time.Duration(cfg.SuspendAfterSec)*time.Second,
		time.Duration(cfg.SuspendPollSec)*time.Second,
	)

	rootCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	queue.Start(rootCtx)

	// Periodically compact the SQLite WAL file so long-running daemons keep tiny disk footprint.
	var bgWG sync.WaitGroup
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-rootCtx.Done():
				return
			case <-ticker.C:
				_ = store.CheckpointWAL()
			}
		}
	}()
	defer bgWG.Wait()

	srv := server.New(cfg, client, store, resolver, queue)
	defer srv.Close()
	// LIFO shutdown order after <-shutdownDone:
	// 1. queue.Stop() drains active push workers & onPlayReady Emby hooks FIRST,
	// 2. srv.Close() closes Emby/MTT/Playlog/Resolver cleanly,
	// 3. bgWG.Wait() & store.Close() run last.
	defer queue.Stop()
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		BaseContext:       func(net.Listener) context.Context { return rootCtx },
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	st := store.Stats()
	ts := srv.Trailer().Stats()
	log.Printf("dbemby-115 v%s listening on http://%s (db=%s, indexed=%d videos / %d codes, trailers=%d items / %d prefixes, loggedIn=%v, qps=%.1f)",
		server.Version, addr, cfg.DBPath, st.Count, st.Codes, ts["items"], ts["prefixes"], client.IsLoggedIn(), cfg.QPS)
	log.Printf("Admin console: http://%s/admin | Userscript: http://%s/javdb-helper.user.js | MTT subpath: http://%s/mtt | AVScan API: http://%s/api/avscan/stats", addr, addr, addr, addr)

	var gwDone <-chan struct{}
	var gwServer *http.Server
	if cfg.MTTListen != "" && srv.MTTLite() != nil {
		gwSrv, doneCh, err := srv.MTTLite().StartGatewayServerWithWait(rootCtx, cfg.MTTListen)
		if err != nil {
			log.Fatalf("start mtt gateway on %s failed: %v", cfg.MTTListen, err)
		}
		gwServer = gwSrv
		gwDone = doneCh
		log.Printf("MTT dedicated gateway listening on http://%s", gwSrv.Addr)
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-rootCtx.Done()
		log.Printf("Shutting down dbemby-115...")
		// Wake up all active SSE streams & long-poll requests immediately so Shutdown completes in milliseconds.
		srv.BeginShutdown()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			_ = httpServer.Close()
		}
		if gwDone != nil {
			select {
			case <-gwDone:
			case <-time.After(11 * time.Second):
				if gwServer != nil {
					_ = gwServer.Close()
				}
			}
		}
	}()

	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("listen failed: %v", err)
	}
	// Ensure HTTP servers have finished draining active handlers before deferred store/srv closes run.
	<-shutdownDone
}
