package main

import (
	"regexp"
	"strings"
	"sync"
	"unicode"
)

const attentionFollow = 5

var addressPrefix = regexp.MustCompile(`^([A-Za-z\[\]\\` + "`" + `^{}|_][A-Za-z0-9\[\]\\` + "`" + `^{}|_-]{0,31})[:,]`)

type attention struct {
	mu      sync.Mutex
	watches map[string]*attentionWatch
}

type attentionWatch struct {
	lines []string
}

type attentionEffect struct {
	burst     []string
	immediate string
}

func newAttention() *attention {
	return &attention{watches: map[string]*attentionWatch{}}
}

func (a *attention) offer(place, speaker, bot, text string, private bool) attentionEffect {
	a.mu.Lock()
	defer a.mu.Unlock()
	text = strings.TrimSpace(text)
	speaker = strings.TrimSpace(speaker)
	if a == nil || text == "" || speaker == "" || place == "" {
		return attentionEffect{}
	}
	if a.watches == nil {
		a.watches = map[string]*attentionWatch{}
	}
	key := place + "\n" + strings.ToLower(speaker)
	watch := a.watches[key]
	if addressesOther(text, bot) {
		var burst []string
		if watch != nil && len(watch.lines) > 0 {
			burst = append([]string(nil), watch.lines...)
		}
		delete(a.watches, key)

		return attentionEffect{burst: burst}
	}
	if mentionsNick(text, bot) || (private && watch == nil) {
		var burst []string
		if watch != nil && len(watch.lines) > 0 {
			burst = append([]string(nil), watch.lines...)
		}
		a.watches[key] = &attentionWatch{}

		return attentionEffect{burst: burst, immediate: text}
	}
	if watch == nil {
		return attentionEffect{}
	}
	watch.lines = append(watch.lines, text)
	if len(watch.lines) < attentionFollow {
		return attentionEffect{}
	}
	burst := append([]string(nil), watch.lines...)
	delete(a.watches, key)

	return attentionEffect{burst: burst}
}

func (e attentionEffect) idle() bool {
	return e.immediate == "" && len(e.burst) == 0
}

func mentionsNick(text, nick string) bool {
	nick = strings.ToLower(strings.TrimSpace(nick))
	if nick == "" {
		return false
	}
	lower := strings.ToLower(text)
	for i := 0; i+len(nick) <= len(lower); {
		j := strings.Index(lower[i:], nick)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isNickChar(rune(lower[j-1]))
		end := j + len(nick)
		after := end == len(lower) || !isNickChar(rune(lower[end]))
		if before && after {
			return true
		}
		i = end
	}

	return false
}

func isNickChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("[]\\`^{}|_-", r)
}

func addressesOther(text, bot string) bool {
	match := addressPrefix.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return false
	}

	return !strings.EqualFold(match[1], strings.TrimSpace(bot))
}

func burstQuestion(lines []string) string {
	return "These following lines are from the same person. If they are talk between other people and not for you, reply with nothing.\n" + strings.Join(lines, "\n")
}
