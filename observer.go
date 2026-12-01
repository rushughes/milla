package main

import (
	"log"
	"strings"
	"time"

	"github.com/lrstanley/girc"
)

func registerObserver(irc *girc.Client, vault *Vault, channelOK func(string) bool) {
	irc.Handlers.AddBg(girc.PRIVMSG, func(_ *girc.Client, event girc.Event) {
		if !isObservedChannel(event, channelOK) {
			return
		}
		line := weechatLine{
			Time: time.Now().UTC(),
			Kind: "msg",
			Nick: event.Source.Name,
			Text: event.Last(),
			Raw:  time.Now().UTC().Format("2006-01-02 15:04:05") + "\t" + event.Source.Name + "\t" + event.Last(),
		}
		if err := vault.record(event.Params[0], line); err != nil {
			log.Print(err)
		}
	})
}

func isObservedChannel(event girc.Event, channelOK func(string) bool) bool {
	if len(event.Params) == 0 || event.Source == nil {
		return false
	}
	target := event.Params[0]
	if !strings.HasPrefix(target, "#") {
		return false
	}
	if channelOK == nil {
		return true
	}

	return channelOK(target)
}

func configuredChannel(appConfig *TomlConfig, channel string) bool {
	if len(appConfig.IrcChannels) == 0 {
		return false
	}
	for _, item := range appConfig.IrcChannels {
		if len(item) > 0 && item[0] == channel {
			return true
		}
	}

	return false
}
