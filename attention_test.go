package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAttentionNameSendsAtOnce(t *testing.T) {
	a := newAttention()
	got := a.offer("#chill", "idimmu", "motoko", "motoko: are you ok?", false)
	if got.immediate != "motoko: are you ok?" || len(got.burst) != 0 {
		t.Fatalf("%#v", got)
	}
	if next := a.offer("#chill", "idimmu", "motoko", "still here", false); !next.idle() {
		t.Fatalf("follow-up was sent early: %#v", next)
	}
}

func TestAttentionOtherPersonClosesTheWatch(t *testing.T) {
	a := newAttention()
	a.offer("#chill", "idimmu", "motoko", "say hi to slk motoko", false)
	a.offer("#chill", "idimmu", "motoko", "there are bugs", false)
	a.offer("#chill", "idimmu", "motoko", "the laptop is slow", false)
	got := a.offer("#chill", "idimmu", "motoko", "slk: never mind", false)
	if got.immediate != "" || len(got.burst) != 2 || got.burst[0] != "there are bugs" || got.burst[1] != "the laptop is slow" {
		t.Fatalf("%#v", got)
	}
	if next := a.offer("#chill", "idimmu", "motoko", "and another thing", false); !next.idle() {
		t.Fatalf("watch stayed open: %#v", next)
	}
}

func TestAttentionFiveFollowUpsAreOnePrompt(t *testing.T) {
	a := newAttention()
	if got := a.offer("#chill", "idimmu", "motoko", "motoko hi", false); got.immediate != "motoko hi" {
		t.Fatal(got)
	}
	for i, line := range []string{"one", "two", "three", "four"} {
		if got := a.offer("#chill", "idimmu", "motoko", line, false); !got.idle() {
			t.Fatalf("line %d sent early: %#v", i, got)
		}
	}
	got := a.offer("#chill", "idimmu", "motoko", "five", false)
	if got.immediate != "" || len(got.burst) != 5 || got.burst[4] != "five" {
		t.Fatalf("%#v", got)
	}
}

func TestAttentionTracksASecondSpeaker(t *testing.T) {
	a := newAttention()
	a.offer("#chill", "idimmu", "motoko", "motoko: hello", false)
	slk := a.offer("#chill", "slk", "motoko", "hi motoko", false)
	if slk.immediate != "hi motoko" {
		t.Fatal(slk)
	}
	if got := a.offer("#chill", "slk", "motoko", "nice weather", false); !got.idle() {
		t.Fatal(got)
	}
	if got := a.offer("#chill", "idimmu", "motoko", "one", false); !got.idle() {
		t.Fatal(got)
	}
	for _, line := range []string{"two", "three", "four", "five"} {
		a.offer("#chill", "idimmu", "motoko", line, false)
	}
	if got := a.offer("#chill", "slk", "motoko", "still sunny", false); !got.idle() {
		t.Fatalf("slk was flushed with idimmu: %#v", got)
	}
}

func TestAttentionDMNeedsNoName(t *testing.T) {
	a := newAttention()
	got := a.offer("dm", "idimmu", "motoko", "hello", true)
	if got.immediate != "hello" {
		t.Fatal(got)
	}
	if next := a.offer("dm", "idimmu", "motoko", "and this", true); !next.idle() {
		t.Fatal(next)
	}
}

func TestAttentionIdleWithoutAName(t *testing.T) {
	a := newAttention()
	if got := a.offer("#chill", "idimmu", "motoko", "sup slk", false); !got.idle() {
		t.Fatal(got)
	}
}

func TestThinkingTruncationRetriesWithoutThinking(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if calls == 1 {
			if !strings.Contains(string(body), `"enable_thinking":true`) {
				t.Errorf("first call thinking: %s", body)
			}
			_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"length","message":{"content":"","reasoning_content":"Thinking Process"}}]}`)

			return
		}
		if strings.Contains(string(body), `"enable_thinking":true`) {
			t.Errorf("retry still thinking: %s", body)
		}
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"hello slk"}}]}`)
	}))
	defer srv.Close()
	t.Setenv("MILLA_LUNA_LOCK", t.TempDir()+"/luna.lock")
	cfg := &TomlConfig{Endpoint: srv.URL + "/v1", Model: "qwen"}
	got, err := lunaChat(context.Background(), cfg, "system", "user", 128, false, false)
	if err != nil || got != "hello slk" || calls != 2 {
		t.Fatalf("got %q err %v calls %d", got, err, calls)
	}
}
