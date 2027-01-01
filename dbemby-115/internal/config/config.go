package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds runtime configuration for dbemby-115.
type Config struct {
	Host            string
	Port            int
	DataDir         string
	DBPath          string
	Root            string
	APIToken        string
	Cookie          string
	MinSizeMB       int64
	QPS             float64
	Burst           int
	SuspendAfterSec int
	SuspendPollSec  int
	AllowOpenAdmin  bool
	MTTListen       string
}

// Load reads configuration from environment variables with sensible defaults.
func Load() Config {
	rawDataDir := strings.TrimSpace(os.Getenv("DBEMBY_DATA_DIR"))
	rawDBPath := strings.TrimSpace(os.Getenv("DBEMBY_DB_PATH"))
	dataDir := rawDataDir
	if dataDir == "" {
		if rawDBPath != "" && rawDBPath != ":memory:" && !strings.HasPrefix(strings.ToLower(rawDBPath), "file::memory:") {
			dataDir = filepath.Dir(rawDBPath)
		} else {
			dataDir = "/opt/dbemby-115/data"
		}
	}
	dbPath := rawDBPath
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "media.db")
	}
	root := strings.Trim(envStr("DBEMBY_ROOT", "nsfw/dbemby"), "/")
	if root == "" {
		root = "nsfw/dbemby"
	}

	return Config{
		Host:            envStr("DBEMBY_HOST", "0.0.0.0"),
		Port:            envInt("DBEMBY_PORT", 11513),
		DataDir:         dataDir,
		DBPath:          dbPath,
		Root:            root,
		APIToken:        strings.TrimSpace(os.Getenv("DBEMBY_API_TOKEN")),
		Cookie:          strings.TrimSpace(os.Getenv("DBEMBY_COOKIE")),
		MinSizeMB:       int64(envInt("DBEMBY_MIN_SIZE_MB", 1024)),
		QPS:             envFloat("DBEMBY_QPS", 6.0),
		Burst:           envInt("DBEMBY_BURST", 10),
		SuspendAfterSec: envInt("DBEMBY_SUSPEND_AFTER_SEC", 15),
		SuspendPollSec:  envInt("DBEMBY_SUSPEND_POLL_SEC", 20),
		AllowOpenAdmin:  envBool("DBEMBY_ALLOW_OPEN_ADMIN", false),
		MTTListen:       strings.TrimSpace(os.Getenv("MTT_LISTEN")),
	}
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envFloat(key string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
