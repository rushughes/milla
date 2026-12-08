package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/lrstanley/girc"
)

type channelList struct {
	Channels []string `json:"channels"`
}

type adminEffect struct {
	reply string
	join  string
	part  string
	verb  string
	asked string
	text  string
}

func channelsFromNames(names []string) [][]string {
	out := make([][]string, 0, len(names))
	for _, name := range names {
		out = append(out, []string{name})
	}

	return out
}

func validChannel(name string) bool {
	if len(name) < 2 || name[0] != '#' {
		return false
	}
	for _, r := range name {
		if r == ',' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}

	return true
}

func channelIndex(names []string, name string) int {
	for i, existing := range names {
		if strings.EqualFold(existing, name) {
			return i
		}
	}

	return -1
}

func formatChannels(names []string) string {
	if len(names) == 0 {
		return "channels:"
	}

	return "channels: " + strings.Join(names, " ")
}

func commandWord(field string) (string, bool) {
	explicit := strings.HasPrefix(field, "/")
	word := strings.TrimPrefix(field, "/")
	word = strings.TrimSuffix(word, ":")

	return strings.ToLower(word), explicit
}

const helpReply = "commands: join, part, channels, help, shutdown, msg"

var exitProcess = os.Exit

func adminBranch(effect adminEffect) string {
	switch effect.verb {
	case "join":
		return "admin join=" + effect.asked
	case "part":
		return "admin part=" + effect.asked
	case "help":
		return "admin help"
	case "shutdown":
		return "admin shutdown"
	case "msg":
		return "admin msg=" + effect.asked
	case "rejected":
		return "admin rejected"
	default:
		return "admin channels"
	}
}

func adminCommand(names []string, line string) ([]string, adminEffect, bool) {
	next := append([]string(nil), names...)
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return next, adminEffect{}, false
	}
	word, explicit := commandWord(fields[0])
	switch word {
	case "channels":
		if len(fields) != 1 {
			if explicit {
				return next, adminEffect{reply: "rejected", verb: "rejected"}, true
			}

			return next, adminEffect{}, false
		}

		return next, adminEffect{reply: formatChannels(next), verb: "channels"}, true
	case "help", "shutdown":
		if len(fields) != 1 {
			if explicit {
				return next, adminEffect{reply: "rejected", verb: "rejected"}, true
			}

			return next, adminEffect{}, false
		}
		reply := helpReply
		if word == "shutdown" {
			reply = "shutting down"
		}

		return next, adminEffect{reply: reply, verb: word}, true
	case "join", "part":
		if len(fields) != 2 || !validChannel(fields[1]) {
			if explicit {
				return next, adminEffect{reply: "rejected", verb: "rejected"}, true
			}

			return next, adminEffect{}, false
		}
		name := fields[1]
		index := channelIndex(next, name)
		effect := adminEffect{reply: formatChannels(next), verb: word, asked: name}
		if word == "join" {
			effect.join = name
			if index < 0 {
				next = append(next, name)
				effect.reply = formatChannels(next)
			}

			return next, effect, true
		}
		if index >= 0 {
			effect.part = next[index]
			kept := make([]string, 0, len(next)-1)
			kept = append(kept, next[:index]...)
			kept = append(kept, next[index+1:]...)
			next = kept
			effect.reply = formatChannels(next)
		}

		return next, effect, true
	case "msg":
		target, body, ok := msgCommand(line)
		if !ok || !validMsgTarget(target) || !validMsgText(body) {
			if explicit {
				return next, adminEffect{reply: "rejected", verb: "rejected"}, true
			}

			return next, adminEffect{}, false
		}

		return next, adminEffect{reply: "sent", verb: "msg", asked: target, text: body}, true
	default:
		return next, adminEffect{}, false
	}
}

func msgCommand(line string) (string, string, bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 || strings.ContainsAny(line, "\r\n\x00\x01") {
		return "", "", false
	}
	word, _ := commandWord(fields[0])
	if word != "msg" {
		return "", "", false
	}

	return fields[1], strings.Join(fields[2:], " "), true
}

func validMsgTarget(name string) bool {
	if validChannel(name) {
		return true
	}
	if name == "" || len(name) > 32 || name[0] == '#' {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(",:\x01", r) {
			return false
		}
	}

	return true
}

func validMsgText(text string) bool {
	if text == "" || len(text) > maxIRCBytes {
		return false
	}

	return !strings.ContainsAny(text, "\r\n\x00\x01")
}

func stripNickPrefix(nick, text string) string {
	text = strings.TrimSpace(text)
	nick = strings.TrimSpace(nick)
	if nick == "" {
		return text
	}
	lower := strings.ToLower(text)
	name := strings.ToLower(nick)
	for _, sep := range []string{":", " "} {
		prefix := name + sep
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(text[len(prefix):])
		}
	}

	return text
}

func commandLine(cfg *TomlConfig, event girc.Event) string {
	nick := ""
	if cfg != nil {
		nick = cfg.IrcNick
	}

	return stripNickPrefix(nick, event.Last())
}

func channelsFile(root string) string {
	return filepath.Join(root, "channels.json")
}

func loadChannels(root string) ([]string, bool, error) {
	data, err := os.ReadFile(channelsFile(root))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}

		return nil, false, err
	}
	var saved channelList
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, false, err
	}
	names := make([]string, 0, len(saved.Channels))
	for _, name := range saved.Channels {
		if validChannel(name) {
			names = append(names, name)
		}
	}

	return names, true, nil
}

func saveChannels(root string, names []string) error {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	payload, err := json.Marshal(channelList{Channels: names})
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	path := channelsFile(root)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o640); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

func applySavedChannels(cfg *TomlConfig) error {
	if cfg == nil || cfg.VaultPath == "" {
		return nil
	}
	names, found, err := loadChannels(cfg.VaultPath)
	if err != nil || !found {
		return err
	}
	cfg.IrcChannels = channelsFromNames(names)

	return nil
}

func replyAdmin(client *girc.Client, event girc.Event, message string) {
	if client == nil {
		return
	}
	SendToIRC(client, event, message, "noop")
}

func dispatchAdmin(holder *atomicConfig, vault *Vault, client *girc.Client, event girc.Event) bool {
	if holder == nil {
		return false
	}
	cfg := holder.Load()
	if !dmReplyAllowed(cfg, event) {
		return false
	}
	line := commandLine(cfg, event)
	next, effect, handled := adminCommand(channelNames(cfg), line)
	if !handled {
		return false
	}
	if effect.verb == "rejected" || effect.verb == "help" || effect.verb == "shutdown" || effect.verb == "msg" {
		infof("%s", adminBranch(effect))
		if effect.verb == "msg" && client != nil && client.IsConnected() {
			client.Cmd.Message(effect.asked, effect.text)
		}
		replyAdmin(client, event, effect.reply)
		if effect.verb == "shutdown" {
			finishShutdown(client, vault)
		}

		return true
	}
	root := ""
	if vault != nil {
		root = vault.Root()
	} else if cfg.VaultPath != "" {
		root = cfg.VaultPath
	}
	if root != "" {
		if err := saveChannels(root, next); err != nil {
			errorf("%v", err)
			infof("admin rejected")
			replyAdmin(client, event, "rejected")

			return true
		}
	}
	infof("%s", adminBranch(effect))
	updated := *cfg
	updated.IrcChannels = channelsFromNames(next)
	holder.Store(&updated)
	if client != nil && client.IsConnected() {
		if effect.join != "" {
			client.Cmd.Join(effect.join)
		}
		if effect.part != "" {
			client.Cmd.Part(effect.part)
		}
	}
	replyAdmin(client, event, effect.reply)

	return true
}

func finishShutdown(client *girc.Client, vault *Vault) {
	if client != nil {
		client.Quit("shutdown")
		deadline := time.Now().Add(2 * time.Second)
		for client.IsConnected() && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if vault != nil {
		if err := vault.Close(); err != nil {
			errorf("%v", err)
		}
	}
	exitProcess(0)
}
