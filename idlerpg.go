package main

import (
	"strings"
	"time"

	"github.com/lrstanley/girc"
)

const idleLoginDelay = 2 * time.Second

func gameChannel(cfg *TomlConfig, place string) bool {
	if cfg == nil {
		return false
	}
	channel := strings.TrimSpace(cfg.IdlerpgChannel)
	if channel == "" || place == "" {
		return false
	}

	return strings.EqualFold(channel, place)
}

func quietGame(cfg *TomlConfig, event girc.Event) bool {
	return gameChannel(cfg, logPlace(event))
}

func redactOperatorMsg(cfg *TomlConfig, event girc.Event) bool {
	if !dmReplyAllowed(cfg, event) {
		return false
	}
	fields := strings.Fields(commandLine(cfg, event))
	if len(fields) == 0 {
		return false
	}
	word, _ := commandWord(fields[0])

	return word == "msg"
}

func idleLoginLine(cfg *TomlConfig) (string, string, bool) {
	if cfg == nil {
		return "", "", false
	}
	user := strings.TrimSpace(cfg.IdlerpgUser)
	pass := cfg.IdlerpgPass
	bot := strings.TrimSpace(cfg.IdlerpgBot)
	if user == "" || pass == "" || bot == "" {
		return "", "", false
	}
	if strings.ContainsAny(user, " \r\n\x00") || strings.ContainsAny(pass, " \r\n\x00") {
		return "", "", false
	}

	return bot, "LOGIN " + user + " " + pass, true
}

func idleRegisterLine(cfg *TomlConfig) (string, string, bool) {
	target, _, ok := idleLoginLine(cfg)
	if !ok {
		return "", "", false
	}
	class := strings.TrimSpace(cfg.IdlerpgClass)
	if class == "" || len(class) > 30 || strings.ContainsAny(class, "\r\n\x00\x01") {
		return "", "", false
	}
	user := strings.TrimSpace(cfg.IdlerpgUser)

	return target, "REGISTER " + user + " " + cfg.IdlerpgPass + " " + class, true
}

func scheduleIdleLogin(client *girc.Client, cfg *TomlConfig, channel string) {
	if client == nil || !gameChannel(cfg, channel) {
		return
	}
	target, login, ok := idleLoginLine(cfg)
	if !ok {
		return
	}
	regTarget, register, regOK := idleRegisterLine(cfg)
	time.AfterFunc(idleLoginDelay, func() {
		if !client.IsConnected() {
			return
		}
		if regOK {
			client.Cmd.Message(regTarget, register)
			time.AfterFunc(idleLoginDelay, func() {
				if !client.IsConnected() {
					return
				}
				client.Cmd.Message(target, login)
			})

			return
		}
		client.Cmd.Message(target, login)
	})
}
