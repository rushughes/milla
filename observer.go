package main

import (
	"strings"
	"time"

	"github.com/lrstanley/girc"
)

func logPlace(event girc.Event) string {
	if len(event.Params) == 0 || event.Params[0] == "" {
		return ""
	}
	if isPrivateQuery(event) {
		return "dm"
	}

	return event.Params[0]
}

func noteSpoken(vault *Vault, target, nick, text string, when time.Time) error {
	if vault == nil || target == "" {
		return nil
	}
	nick = strings.TrimSpace(nick)
	text = strings.TrimSpace(text)
	if nick == "" || text == "" {
		return nil
	}
	when = when.UTC()

	return vault.record(target, weechatLine{
		Time: when,
		Kind: "msg",
		Nick: nick,
		Text: text,
		Raw:  when.Format("2006-01-02 15:04:05") + "\t" + nick + "\t" + text,
	})
}
