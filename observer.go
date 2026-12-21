package main

import (
	"strings"
	"time"

	"github.com/lrstanley/girc"
)

func dmPlace(nick string) string {
	slug := slugNick(nick)
	if slug == "" {
		return "dm"
	}

	return "dm-" + slug
}

func logPlace(event girc.Event) string {
	if len(event.Params) == 0 || event.Params[0] == "" {
		return ""
	}
	if isPrivateQuery(event) {
		nick := ""
		if event.Source != nil {
			nick = event.Source.Name
		}

		return dmPlace(nick)
	}

	return event.Params[0]
}

func privatePlace(place string) bool {
	return place == "dm" || strings.HasPrefix(place, "dm-")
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
