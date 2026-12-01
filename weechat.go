package main

import (
	"bufio"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type weechatLine struct {
	Time     time.Time
	Kind     string
	Nick     string
	NewNick  string
	Hostmask string
	Text     string
	Raw      string
}

var (
	joinPattern = regexp.MustCompile(`^(\S+) \(([^)]+)\) has joined (\S+)`)
	quitPattern = regexp.MustCompile(`^(\S+) \(([^)]+)\) has quit\b`)
	nickPattern = regexp.MustCompile(`^(\S+) is now known as (\S+)`)
	modePattern = regexp.MustCompile(`^Mode (\S+) \[([^\]]+)\] by (\S+)`)
)

func channelFromWeechatName(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".weechatlog")
	if i := strings.LastIndex(base, "."); i >= 0 {
		return base[i+1:]
	}

	return base
}

func parseWeechatLine(raw string) (weechatLine, error) {
	raw = strings.TrimRight(raw, "\r\n")
	parts := strings.SplitN(raw, "\t", 3)
	if len(parts) < 2 {
		return weechatLine{}, fmt.Errorf("short weechat line")
	}

	when, err := time.ParseInLocation("2006-01-02 15:04:05", parts[0], time.UTC)
	if err != nil {
		return weechatLine{}, err
	}

	line := weechatLine{Time: when, Raw: raw}
	prefix := parts[1]
	rest := ""
	if len(parts) == 3 {
		rest = parts[2]
	}

	switch prefix {
	case "-->":
		line.Kind = "join"
		if m := joinPattern.FindStringSubmatch(rest); m != nil {
			line.Nick = m[1]
			line.Hostmask = m[2]
			line.Text = rest
		} else {
			line.Kind = "other"
			line.Text = rest
		}
	case "<--":
		line.Kind = "quit"
		if m := quitPattern.FindStringSubmatch(rest); m != nil {
			line.Nick = m[1]
			line.Hostmask = m[2]
			line.Text = rest
		} else {
			line.Kind = "other"
			line.Text = rest
		}
	case "--":
		line.Text = rest
		if m := nickPattern.FindStringSubmatch(rest); m != nil {
			line.Kind = "nick"
			line.Nick = m[1]
			line.NewNick = m[2]
		} else if m := modePattern.FindStringSubmatch(rest); m != nil {
			line.Kind = "mode"
			line.Text = rest
			line.Nick = modeTarget(m[2])
		} else {
			line.Kind = "other"
		}
	default:
		line.Kind = "msg"
		line.Nick = stripModePrefix(prefix)
		line.Text = rest
	}

	return line, nil
}

func stripModePrefix(nick string) string {
	return strings.TrimLeft(nick, "~&@%+")
}

func modeTarget(modes string) string {
	fields := strings.Fields(modes)
	if len(fields) == 0 {
		return ""
	}
	mode := fields[0]
	args := fields[1:]
	argn := 0
	for _, flag := range mode {
		if flag == '+' || flag == '-' {
			continue
		}
		if argn >= len(args) {
			break
		}
		if strings.ContainsRune("ovhaq", flag) {
			return args[argn]
		}
		argn++
	}

	return ""
}

func readWeechat(r io.Reader, fn func(weechatLine) error) (int, error) {
	sc := bufio.NewScanner(r)
	buf := make([]byte, 64*1024)
	sc.Buffer(buf, 1024*1024)
	n := 0
	var last time.Time
	for sc.Scan() {
		n++
		text := sc.Text()
		line, err := parseWeechatLine(text)
		if err != nil {
			when := last
			if when.IsZero() {
				when = time.Unix(0, 0).UTC()
			}
			line = weechatLine{Time: when, Kind: "other", Raw: text, Text: text}
		} else {
			last = line.Time
		}
		if err := fn(line); err != nil {
			return n, err
		}
	}
	if err := sc.Err(); err != nil {
		return n, err
	}

	return n, nil
}
