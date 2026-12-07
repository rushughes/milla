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

func hostmask(event girc.Event) string {
	if event.Source == nil || event.Source.Ident == "" || event.Source.Host == "" {
		return ""
	}

	return event.Source.Ident + "@" + event.Source.Host
}

func accountAllowed(appConfig *TomlConfig, event girc.Event) bool {
	if appConfig == nil || appConfig.AllowedAccount == "" {
		return false
	}

	return accountFromEvent(event) == appConfig.AllowedAccount
}

func senderAllowed(appConfig *TomlConfig, event girc.Event) bool {
	if accountAllowed(appConfig, event) {
		return true
	}
	if appConfig == nil || appConfig.AllowedHost == "" {
		return false
	}

	return hostmask(event) == appConfig.AllowedHost
}

func dmReplyAllowed(appConfig *TomlConfig, event girc.Event) bool {
	return isPrivateQuery(event) && senderAllowed(appConfig, event)
}

func conversational(appConfig *TomlConfig, event girc.Event) bool {
	if appConfig == nil || event.Source == nil || event.Source.Name == "" {
		return false
	}
	if strings.EqualFold(event.Source.Name, appConfig.IrcNick) {
		return false
	}
	if senderAllowed(appConfig, event) {
		return true
	}

	return appConfig.ReplyAll
}

func chatTurn(appConfig *TomlConfig, client *girc.Client, event girc.Event) (string, bool) {
	if !conversational(appConfig, event) {
		return "", false
	}

	prompt := event.Last()
	if strings.HasPrefix(prompt, appConfig.IrcNick+": ") {
		prompt = strings.TrimPrefix(prompt, appConfig.IrcNick+": ")
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return "", false
	}

	if strings.HasPrefix(prompt, "/") {
		runCommand(client, event, appConfig)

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
