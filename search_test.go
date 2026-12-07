package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWebSearchIncludesPageText(t *testing.T) {
	var searches int
	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		searches++
		if r.Header.Get("X-Subscription-Token") != "test-key" {
			t.Errorf("token header = %q", r.Header.Get("X-Subscription-Token"))
		}
		if r.URL.Query().Get("q") != "earthquake safety" {
			t.Errorf("query = %q", r.URL.Query().Get("q"))
		}
		if r.URL.Query().Get("count") != "3" {
			t.Errorf("count = %q", r.URL.Query().Get("count"))
		}
		fmt.Fprintf(w, `{"web":{"results":[{"title":"Quake advice","url":"http://%s/page","description":"snippet only"}]}}`, r.Host)
	})
	mux.HandleFunc("/page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><body>Drop, cover, and hold on during shaking.</body></html>")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	restoreSearchEndpoint(t, srv.URL+"/search")

	fetch := func(ctx context.Context, rawURL string) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return "", err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", err
		}

		return htmlToText(string(body)), nil
	}
	web := gatherWeb(context.Background(), "test-key", searchQuery("milla earthquake safety", "milla"), fetch, false)
	if searches != 1 || !strings.Contains(web, "Drop, cover, and hold on") || strings.Contains(web, "snippet only") {
		t.Fatalf("searches=%d web=%s", searches, web)
	}
	packed := withWeb("## Dossiers\n\n## Message\nhello\n", web)
	message := strings.Index(packed, "## Message")
	webAt := strings.Index(packed, "## Web")
	if webAt < 0 || message < webAt || !strings.Contains(packed, "Quake advice") {
		t.Fatal(packed)
	}
}

func TestGreetingDoesNotSearch(t *testing.T) {
	searches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		searches++
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer srv.Close()
	restoreSearchEndpoint(t, srv.URL)

	for _, prompt := range []string{"yo", "hey", "hi milla", "hi motoko", "yo milla wassap", "good morning"} {
		web := gatherWeb(context.Background(), "test-key", prompt, SafeFetch, false)
		if web != "" || searches != 0 {
			t.Fatalf("prompt %q searches=%d web=%s", prompt, searches, web)
		}
	}
	if !isGreeting("hey") || isGreeting("thoughts about my quake strategy") {
		t.Fatal("greeting check")
	}
}

func TestWebSearchUsesSnippetWhenPageIsPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"web":{"results":[{"title":"Quake advice","url":"http://127.0.0.1/private","description":"public snippet"}]}}`)
	}))
	defer srv.Close()
	restoreSearchEndpoint(t, srv.URL)

	web := gatherWeb(context.Background(), "test-key", "earthquake safety", SafeFetch, false)
	if !strings.Contains(web, "public snippet") || !strings.Contains(web, "http://127.0.0.1/private") {
		t.Fatal(web)
	}
}

func TestWebSearchDoesNotLogTheToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"web":{"results":[{"title":"Quake advice","url":"http://127.0.0.1/secret","description":"public snippet"}]}}`)
	}))
	defer srv.Close()
	restoreSearchEndpoint(t, srv.URL)

	var buf strings.Builder
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	web := gatherWeb(context.Background(), "brave-token-not-for-logs", "earthquake safety", SafeFetch, true)
	if strings.Contains(buf.String(), "brave-token-not-for-logs") {
		t.Fatal(buf.String())
	}
	if !strings.Contains(buf.String(), "web search query=") || !strings.Contains(buf.String(), "Quake advice") || !strings.Contains(web, "public snippet") {
		t.Fatalf("log=%s web=%s", buf.String(), web)
	}
}

func TestWebSectionStaysBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"web":{"results":[{"title":"Long page","url":"http://%s/page","description":"short"}]}}`, r.Host)
	}))
	defer srv.Close()
	restoreSearchEndpoint(t, srv.URL+"/search")

	fetch := func(context.Context, string) (string, error) {
		return strings.Repeat("word ", 5000), nil
	}
	web := gatherWeb(context.Background(), "test-key", "earthquake safety", fetch, false)
	if len(web) > webSectionBytes || !strings.Contains(web, "Long page") || strings.Contains(web, "short") {
		t.Fatalf("len=%d web=%s", len(web), web[:min(200, len(web))])
	}
}

func TestEmptySearchKeySkipsTheNetwork(t *testing.T) {
	searches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		searches++
	}))
	defer srv.Close()
	restoreSearchEndpoint(t, srv.URL)
	if web := gatherWeb(context.Background(), "", "earthquake safety", SafeFetch, false); web != "" || searches != 0 {
		t.Fatalf("searches=%d web=%s", searches, web)
	}
}

func restoreSearchEndpoint(t *testing.T, endpoint string) {
	t.Helper()
	prev := braveSearchEndpoint
	braveSearchEndpoint = endpoint
	t.Cleanup(func() { braveSearchEndpoint = prev })
}
