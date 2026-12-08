package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogFileRotatesByUTCDay(t *testing.T) {
	dir := t.TempDir()
	var journal bytes.Buffer
	level := &slog.LevelVar{}
	level.Set(slog.LevelInfo)
	sink := &logSink{dir: dir, journal: &journal, level: level}
	when := time.Date(2026, 12, 8, 23, 0, 0, 0, time.UTC)
	sink.now = func() time.Time { return when }
	handler := &botHandler{sink: sink}
	write := func(msg string) {
		t.Helper()
		if err := handler.Handle(context.Background(), slog.NewRecord(when, slog.LevelInfo, msg, 0)); err != nil {
			t.Fatal(err)
		}
	}
	write("monday")
	when = time.Date(2026, 12, 9, 0, 30, 0, 0, time.UTC)
	write("tuesday")
	monday, err := os.ReadFile(filepath.Join(dir, "2026-12-08.log"))
	if err != nil {
		t.Fatal(err)
	}
	tuesday, err := os.ReadFile(filepath.Join(dir, "2026-12-09.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(monday), "monday") || strings.Contains(string(monday), "tuesday") || strings.Contains(string(monday), "<6>") {
		t.Fatal(string(monday))
	}
	if !strings.Contains(string(tuesday), "tuesday") || strings.Contains(string(tuesday), "monday") || strings.Contains(string(tuesday), "<6>") {
		t.Fatal(string(tuesday))
	}
	if !strings.Contains(journal.String(), "<6>") || !strings.Contains(journal.String(), "monday") || !strings.Contains(journal.String(), "tuesday") {
		t.Fatal(journal.String())
	}
}

func TestLogFileFailureStaysUp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var journal bytes.Buffer
	level := &slog.LevelVar{}
	level.Set(slog.LevelInfo)
	sink := &logSink{dir: dir, journal: &journal, level: level}
	handler := &botHandler{sink: sink}
	if err := handler.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, "still up", 0)); err != nil {
		t.Fatal(err)
	}
	got := journal.String()
	if !strings.Contains(got, "<6>") || !strings.Contains(got, "still up") || !strings.Contains(got, "<3>") {
		t.Fatal(got)
	}
}

func captureBotLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	botSink.mu.Lock()
	prevJournal := botSink.journal
	prevDir := botSink.dir
	prevLevel := botLevel.Level()
	botSink.journal = &buf
	botSink.dir = ""
	if botSink.file != nil {
		_ = botSink.file.Close()
		botSink.file = nil
		botSink.day = ""
	}
	botLevel.Set(slog.LevelDebug)
	botSink.mu.Unlock()
	t.Cleanup(func() {
		botSink.mu.Lock()
		botSink.journal = prevJournal
		botSink.dir = prevDir
		botLevel.Set(prevLevel)
		botSink.mu.Unlock()
	})

	return &buf
}
