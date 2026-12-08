package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const botLogDir = "/var/lib/milla/log"

var (
	botLevel = &slog.LevelVar{}
	botSink  = &logSink{journal: os.Stderr, level: botLevel}
)

func init() {
	botLevel.Set(slog.LevelInfo)
	slog.SetDefault(slog.New(&botHandler{sink: botSink}))
}

func setVerboseLogging(on bool) {
	if on {
		botLevel.Set(slog.LevelDebug)

		return
	}
	botLevel.Set(slog.LevelInfo)
}

func enableBotLogFile(dir string) {
	botSink.mu.Lock()
	botSink.dir = dir
	botSink.mu.Unlock()
}

func debugf(format string, args ...any) { slog.Debug(sprintf(format, args...)) }
func infof(format string, args ...any)  { slog.Info(sprintf(format, args...)) }
func warnf(format string, args ...any)  { slog.Warn(sprintf(format, args...)) }
func errorf(format string, args ...any) { slog.Error(sprintf(format, args...)) }

func sprintf(format string, args ...any) string {
	if len(args) == 0 {
		return format
	}

	return fmt.Sprintf(format, args...)
}

type logSink struct {
	mu      sync.Mutex
	dir     string
	journal io.Writer
	file    *os.File
	day     string
	openErr string
	level   *slog.LevelVar
	now     func() time.Time
}

func (s *logSink) clock() time.Time {
	if s.now != nil {
		return s.now()
	}

	return time.Now()
}

func (s *logSink) emit(level slog.Level, line []byte) {
	if len(line) == 0 {
		return
	}
	if s.journal != nil {
		fmt.Fprintf(s.journal, "<%d>%s", syslogPriority(level), line)
	}
	s.writeFile(line)
}

func (s *logSink) writeFile(line []byte) {
	if s.dir == "" {
		return
	}
	s.rotate()
	if s.file == nil {
		return
	}
	if _, err := s.file.Write(line); err != nil {
		s.note(err)
	}
}

func (s *logSink) rotate() {
	day := s.clock().UTC().Format("2006-01-02")
	if s.file != nil && s.day == day {
		return
	}
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		s.note(err)
		s.dropFile()

		return
	}
	f, err := os.OpenFile(filepath.Join(s.dir, day+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		s.note(err)
		s.dropFile()

		return
	}
	s.dropFile()
	s.file = f
	s.day = day
	s.openErr = ""
}

func (s *logSink) dropFile() {
	if s.file == nil {
		return
	}
	_ = s.file.Close()
	s.file = nil
	s.day = ""
}

func (s *logSink) note(err error) {
	if err == nil || s.journal == nil {
		return
	}
	msg := err.Error()
	if msg == s.openErr {
		return
	}
	s.openErr = msg
	fmt.Fprintf(s.journal, "<3>%s\n", msg)
}

func syslogPriority(level slog.Level) int {
	switch {
	case level >= slog.LevelError:
		return 3
	case level >= slog.LevelWarn:
		return 4
	case level >= slog.LevelInfo:
		return 6
	default:
		return 7
	}
}

type botHandler struct {
	sink  *logSink
	attrs []slog.Attr
}

func (h *botHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.sink.level.Level()
}

func (h *botHandler) Handle(_ context.Context, r slog.Record) error {
	rec := r.Clone()
	if len(h.attrs) > 0 {
		rec.AddAttrs(h.attrs...)
	}
	line := formatRecord(rec)
	h.sink.mu.Lock()
	defer h.sink.mu.Unlock()
	h.sink.emit(rec.Level, line)

	return nil
}

func formatRecord(r slog.Record) []byte {
	when := r.Time
	if when.IsZero() {
		when = time.Now()
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "%s %s %s", when.UTC().Format("2006-01-02 15:04:05"), levelName(r.Level), r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&buf, " %s=%s", a.Key, a.Value.String())

		return true
	})
	buf.WriteByte('\n')

	return buf.Bytes()
}

func levelName(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "ERROR"
	case level >= slog.LevelWarn:
		return "WARN"
	case level >= slog.LevelInfo:
		return "INFO"
	default:
		return "DEBUG"
	}
}

func (h *botHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	next.attrs = append(append([]slog.Attr{}, h.attrs...), attrs...)

	return &next
}

func (h *botHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h

	return &next
}
