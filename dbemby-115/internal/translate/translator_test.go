package translate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"dbemby-115/internal/media"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTranslator_GoogleFallbackAndSQLiteCache(t *testing.T) {
	store, err := media.OpenStore(filepath.Join(t.TempDir(), "media.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	var calls atomic.Int32
	tr := New(store, Config{Provider: "google", TargetLang: "zh-CN"})
	tr.cli = &http.Client{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			// Simulate first endpoint 429, second endpoint (clients5) 200
			if strings.Contains(r.URL.Host, "translate.google.com") {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{},
					Body:       io.NopCloser(strings.NewReader("rate limited")),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`[["新人！独家首发美少女","ja"]]`)),
			}, nil
		}),
	}

	res1, err := tr.Translate(context.Background(), "新人！専属デビュー 美少女", nil, false)
	if err != nil {
		t.Fatalf("google translate failed: %v", err)
	}
	if res1.Translated != "新人！独家首发美少女" || res1.Cached || res1.Provider != "google" {
		t.Fatalf("unexpected translate result: %+v", res1)
	}
	afterFirst := calls.Load()

	// New Translator instance backed by same SQLite must return cached with 0 HTTP calls!
	tr2 := New(store, Config{Provider: "google", TargetLang: "zh-CN"})
	tr2.cli = tr.cli
	res2, err := tr2.Translate(context.Background(), "新人！専属デビュー 美少女", nil, false)
	if err != nil {
		t.Fatalf("cached translate failed: %v", err)
	}
	if !res2.Cached || res2.Translated != "新人！独家首发美少女" || calls.Load() != afterFirst {
		t.Fatalf("expected SQLite cache hit with 0 HTTP calls: res=%+v calls=%d/%d", res2, calls.Load(), afterFirst)
	}

	cleared, err := tr2.ClearCache()
	if err != nil || cleared != 1 {
		t.Fatalf("expected 1 cleared cache row, got cleared=%d err=%v", cleared, err)
	}
}

func TestTranslator_OpenAISingleAndBatch(t *testing.T) {
	store, err := media.OpenStore(filepath.Join(t.TempDir(), "media.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	var batchCalls atomic.Int32
	mockOpenAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		userMsg := ""
		if len(req.Messages) > 0 {
			userMsg = req.Messages[len(req.Messages)-1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(userMsg, `"0"`) && strings.Contains(userMsg, `"1"`) {
			batchCalls.Add(1)
			_, _ = w.Write([]byte("{\"choices\":[{\"message\":{\"content\":\"```json\\n{\\\"0\\\":\\\"中文标题一\\\",\\\"1\\\":\\\"中文标题二\\\"}\\n```\"}}]}"))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"「单条中文标题」"}}]}`))
	}))
	defer mockOpenAI.Close()

	tr := New(store, Config{
		Provider:      "openai",
		TargetLang:    "zh-CN",
		OpenAIBaseURL: mockOpenAI.URL + "/v1",
		OpenAIAPIKey:  "sk-test-key",
		OpenAIModel:   "gpt-4o-mini",
	})

	single, err := tr.Translate(context.Background(), "テスト単発タイトル", nil, false)
	if err != nil {
		t.Fatalf("openai single failed: %v", err)
	}
	if single.Translated != "单条中文标题" || single.Provider != "openai" {
		t.Fatalf("unexpected openai single result: %+v", single)
	}

	batchMap, prov, err := tr.TranslateBatch(context.Background(), []string{"タイトル1", "タイトル2"}, nil)
	if err != nil {
		t.Fatalf("openai batch failed: %v", err)
	}
	if prov != "openai" || batchMap["タイトル1"] != "中文标题一" || batchMap["タイトル2"] != "中文标题二" || batchCalls.Load() != 1 {
		t.Fatalf("unexpected openai batch result: prov=%q map=%+v calls=%d", prov, batchMap, batchCalls.Load())
	}

	// Second batch call hits cache with 0 upstream calls
	batchMap2, _, err := tr.TranslateBatch(context.Background(), []string{"タイトル1", "タイトル2"}, nil)
	if err != nil || batchMap2["タイトル1"] != "中文标题一" || batchCalls.Load() != 1 {
		t.Fatalf("expected cached batch hit: err=%v map=%+v calls=%d", err, batchMap2, batchCalls.Load())
	}
}

func TestGlossary_MatchAndExtractWords(t *testing.T) {
	zh, ok := LookupGlossary("極上")
	if !ok || !strings.Contains(zh, "最好") {
		t.Fatalf("expected 極上 in builtin glossary, got ok=%v zh=%q", ok, zh)
	}
	hits := MatchGlossary("極上！新人専属デビュー 密着エステ", 8)
	if len(hits) < 4 {
		t.Fatalf("expected >=4 glossary hits, got %+v", hits)
	}
	if hits[0].Word != "極上" || !strings.Contains(hits[0].Zh, "最好") {
		t.Fatalf("expected 極上 first in appearance order, got %+v", hits)
	}

	store, err := media.OpenStore(filepath.Join(t.TempDir(), "media.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	tr := New(store, Config{Provider: "google", TargetLang: "zh-CN"})
	tr.cli = &http.Client{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`[[["演示释义","ja"]]]`)),
			}, nil
		}),
	}
	words := tr.ExtractWords(context.Background(), "極上 書類を落とす 特別企画", nil)
	foundGokujo := false
	for _, w := range words {
		if w.Word == "極上" && strings.Contains(w.Zh, "最好") {
			foundGokujo = true
		}
	}
	if !foundGokujo || len(words) < 2 {
		t.Fatalf("unexpected ExtractWords output: %+v", words)
	}
}
