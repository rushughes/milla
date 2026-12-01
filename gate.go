package main

import (
	"strings"
	"unicode/utf8"

	"github.com/lrstanley/girc"
)

const (
	maxIRCLines = 8
	maxIRCBytes = 400
)

func accountFromEvent(event girc.Event) string {
	if event.Tags == nil {
		return ""
	}

	return event.Tags["account"]
}

func isPrivateQuery(event girc.Event) bool {
	if len(event.Params) == 0 || event.Params[0] == "" {
		return false
	}

	switch event.Params[0][0] {
	case '#', '&', '+', '!':
		return false
	default:
		return true
	}
}

func accountAllowed(appConfig *TomlConfig, event girc.Event) bool {
	if appConfig == nil || appConfig.AllowedAccount == "" {
		return false
	}

	return accountFromEvent(event) == appConfig.AllowedAccount
}

func dmReplyAllowed(appConfig *TomlConfig, event girc.Event) bool {
	return isPrivateQuery(event) && accountAllowed(appConfig, event)
}

func chatTurn(appConfig *TomlConfig, client *girc.Client, event girc.Event) (string, bool) {
	text := event.Last()
	addressed := strings.HasPrefix(text, appConfig.IrcNick+": ")
	if !addressed && !isPrivateQuery(event) {
		return "", false
	}

	prompt := text
	if addressed {
		prompt = strings.TrimPrefix(text, appConfig.IrcNick+": ")
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", false
	}

	if strings.HasPrefix(prompt, "/") {
		runCommand(client, event, appConfig)

		return "", false
	}

	if !dmReplyAllowed(appConfig, event) {
		return "", false
	}

	return prompt, true
}

func sanitizeIRCReply(message string) []string {
	message = strings.ReplaceAll(message, "\r\n", "\n")
	message = strings.ReplaceAll(message, "\r", "\n")
	message = strings.ReplaceAll(message, "\x00", "")

	parts := strings.Split(message, "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if len(part) > maxIRCBytes {
			part = trimUTF8(part, maxIRCBytes)
		}
		out = append(out, part)
		if len(out) == maxIRCLines {
			break
		}
	}

	return out
}

func trimUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	return s[:cut]
}
