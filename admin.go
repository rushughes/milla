package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

const helpReply = "commands: join, part, channels, help, shutdown, sleep, wake, ignore, unignore, status, mirror, msg"

const (
	sleepLinePrompt = "Say you are going to sleep. One or two sentences. Do not mention an order, a file, or who asked."
	wakeLinePrompt  = "Say good morning. One or two sentences. Do not mention an order, a file, or who asked."
)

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
	case "sleep":
		return "admin sleep"
	case "wake":
		return "admin wake"
	case "status":
		return "admin status"
	case "ignore":
		return "admin ignore=" + effect.asked
	case "unignore":
		return "admin unignore=" + effect.asked
	case "msg":
		return "admin msg=" + effect.asked
	case "mirror":
		if effect.asked == "" {
			return "admin mirror"
		}

		return "admin mirror=" + effect.asked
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
	case "help", "shutdown", "sleep", "wake":
		if len(fields) != 1 {
			if explicit {
				return next, adminEffect{reply: "rejected", verb: "rejected"}, true
			}

			return next, adminEffect{}, false
		}
		reply := helpReply
		switch word {
		case "shutdown":
			reply = "shutting down"
		case "sleep":
			reply = "sleeping"
		case "wake":
			reply = "awake"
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
	if cfg.Asleep && !operatorAsleepCommand(cfg, event) {
		return true
	}
	line := commandLine(cfg, event)
	next, effect, handled := adminCommand(channelNames(cfg), line)
	if !handled {
		if mirrorEffect, mirrorHandled := mirrorCommand(line); mirrorHandled {
			if mirrorEffect.verb == "rejected" {
				infof("%s", adminBranch(mirrorEffect))
				replyAdmin(client, event, mirrorEffect.reply)

				return true
			}

			return finishMirror(holder, vault, client, event, mirrorEffect)
		}
		ignored, ignoreEffect, ignoreHandled := ignoreCommand(cfg.Ignored, cfg.IrcNick, liveNick(client, cfg.IrcNick), cfg.Asleep, line)
		if !ignoreHandled {
			return false
		}

		return finishIgnore(holder, vault, client, event, ignored, ignoreEffect)
	}
	if effect.verb == "sleep" || effect.verb == "wake" {
		return finishSleep(holder, vault, client, event, effect)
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

type sleepState struct {
	Asleep bool `json:"asleep"`
}

func sleepFile(root string) string {
	return filepath.Join(root, "sleep.json")
}

func loadSleep(root string) (bool, error) {
	if root == "" {
		return false, nil
	}
	data, err := os.ReadFile(sleepFile(root))
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}

		return true, err
	}
	var saved sleepState
	if err := json.Unmarshal(data, &saved); err != nil {
		return true, err
	}

	return saved.Asleep, nil
}

func saveSleep(root string, asleep bool) error {
	if root == "" {
		return errors.New("sleep state has no vault")
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	payload, err := json.Marshal(sleepState{Asleep: asleep})
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	path := sleepFile(root)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o640); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

func applySavedSleep(cfg *TomlConfig) error {
	if cfg == nil || cfg.VaultPath == "" {
		return nil
	}
	asleep, err := loadSleep(cfg.VaultPath)
	cfg.Asleep = asleep

	return err
}

func (a *atomicConfig) commitSleep(root string, asleep bool) error {
	if a == nil {
		return errors.New("sleep state has no config")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := saveSleep(root, asleep); err != nil {
		return err
	}
	if a.cfg != nil {
		next := *a.cfg
		next.Asleep = asleep
		a.cfg = &next
	}

	return nil
}

func operatorVerb(cfg *TomlConfig, event girc.Event) (string, bool) {
	if !dmReplyAllowed(cfg, event) {
		return "", false
	}
	fields := strings.Fields(commandLine(cfg, event))
	if len(fields) != 1 {
		return "", false
	}
	word, _ := commandWord(fields[0])
	if word == "" {
		return "", false
	}

	return word, true
}

func asleepNow(holder *atomicConfig) bool {
	if holder == nil {
		return false
	}
	cfg := holder.Load()

	return cfg != nil && cfg.Asleep
}

func operatorAsleepCommand(cfg *TomlConfig, event girc.Event) bool {
	if !dmReplyAllowed(cfg, event) {
		return false
	}
	fields := strings.Fields(commandLine(cfg, event))
	if len(fields) == 0 {
		return false
	}
	word, _ := commandWord(fields[0])
	switch word {
	case "wake", "status", "ignore", "unignore", "mirror":
		return true
	default:
		return false
	}
}

func ignoreWhileAsleep(holder *atomicConfig, vault *Vault, client *girc.Client, event girc.Event) bool {
	if holder == nil {
		return false
	}
	cfg := holder.Load()
	if cfg == nil || !cfg.Asleep {
		return false
	}
	if operatorAsleepCommand(cfg, event) {
		dispatchAdmin(holder, vault, client, event)

		return true
	}
	nick := ""
	if event.Source != nil {
		nick = event.Source.Name
	}
	if isPrivateQuery(event) && event.Source != nil && !redactOperatorMsg(cfg, event) {
		place := logPlace(event)
		if err := noteSpoken(vault, place, event.Source.Name, event.Last(), time.Now()); err != nil {
			errorf("%v", err)
		}
		journalEvent(vault, cfg, event, place, event.Last(), "", "asleep")
	}
	infof("asleep ignored nick=%s", nick)

	return true
}

func finishSleep(holder *atomicConfig, vault *Vault, client *girc.Client, event girc.Event, effect adminEffect) bool {
	cfg := holder.Load()
	root := ""
	if vault != nil {
		root = vault.Root()
	} else if cfg != nil {
		root = cfg.VaultPath
	}
	if root == "" {
		infof("admin rejected")
		replyAdmin(client, event, "rejected")

		return true
	}
	asleep := effect.verb == "sleep"
	if err := holder.commitSleep(root, asleep); err != nil {
		errorf("%v", err)
		infof("admin rejected")
		replyAdmin(client, event, "rejected")

		return true
	}
	infof("%s", adminBranch(effect))
	replyAdmin(client, event, effect.reply)
	if err := announceTransition(holder, vault, client, asleep); err != nil {
		errorf("%v", err)
		replyAdmin(client, event, "announcement failed")
	}

	return true
}

func announceChannels(cfg *TomlConfig) []string {
	var out []string
	for _, name := range channelNames(cfg) {
		if gameChannel(cfg, name) || strings.EqualFold(name, "#idlerpg") {
			continue
		}
		out = append(out, name)
	}

	return out
}

var announceLine = announceWithLuna

func announceWithLuna(cfg *TomlConfig, vault *Vault, asleep bool) (string, error) {
	if cfg == nil {
		return "", errors.New("no config")
	}
	root := cfg.VaultPath
	if vault != nil && vault.Root() != "" {
		root = vault.Root()
	}
	user := wakeLinePrompt
	if asleep {
		user = sleepLinePrompt
	}

	return lunaChat(context.Background(), cfg, replyPrompt(root, cfg.SystemPrompt), user, 128, false, cfg.Verbose)
}

var sendChannelLine = func(client *girc.Client, channel, text string) {
	if client == nil || !client.IsConnected() {
		return
	}
	client.Cmd.Message(channel, text)
}

func deliverAnnouncement(client *girc.Client, vault *Vault, cfg *TomlConfig, text string) {
	lines := sanitizeIRCReply(text)
	if len(lines) == 0 || cfg == nil {
		return
	}
	body := strings.Join(lines, " ")
	for _, name := range announceChannels(cfg) {
		for _, line := range lines {
			sendChannelLine(client, name, line)
		}
		if err := noteSpoken(vault, name, cfg.IrcNick, body, time.Now()); err != nil {
			errorf("%v", err)
		}
	}
}

func announceTransition(holder *atomicConfig, vault *Vault, client *girc.Client, asleep bool) error {
	if holder == nil {
		return errors.New("no config")
	}
	cfg := holder.Load()
	text, err := announceLine(cfg, vault, asleep)
	if err != nil {
		return err
	}
	if len(sanitizeIRCReply(text)) == 0 {
		return fmt.Errorf("empty announcement")
	}
	deliverAnnouncement(client, vault, cfg, text)

	return nil
}

func formatIgnore(names []string) string {
	if len(names) == 0 {
		return "ignore:"
	}

	return "ignore: " + strings.Join(names, " ")
}

func validIgnoreNick(name, bot string) bool {
	if name == "" || len(name) > 32 {
		return false
	}
	switch name[0] {
	case '#', '&', '+', '!':
		return false
	}
	if bot != "" && strings.EqualFold(name, bot) {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(",:\x01", r) {
			return false
		}
	}

	return true
}

func ignoreIndex(names []string, nick string) int {
	for i, name := range names {
		if strings.EqualFold(name, nick) {
			return i
		}
	}

	return -1
}

func nickIgnored(cfg *TomlConfig, nick string) bool {
	nick = strings.TrimSpace(nick)
	if cfg == nil || nick == "" {
		return false
	}

	return ignoreIndex(cfg.Ignored, nick) >= 0
}

func statusReply(asleep bool, live, configured string, names []string) string {
	state := "awake"
	if asleep {
		state = "asleep"
	}
	nick := strings.TrimSpace(live)
	if nick == "" {
		nick = strings.TrimSpace(configured)
	}
	line := nick + " is " + state
	if configured != "" && nick != "" && !strings.EqualFold(nick, configured) {
		line += " (configured " + configured + ")"
	}

	return line + "\n" + formatIgnore(names)
}

func ignoreCommand(ignored []string, botNick, live string, asleep bool, line string) ([]string, adminEffect, bool) {
	next := append([]string(nil), ignored...)
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return next, adminEffect{}, false
	}
	word, explicit := commandWord(fields[0])
	switch word {
	case "status":
		if len(fields) != 1 {
			if explicit {
				return next, adminEffect{reply: "rejected", verb: "rejected"}, true
			}

			return next, adminEffect{}, false
		}

		return next, adminEffect{reply: statusReply(asleep, live, botNick, next), verb: "status"}, true
	case "ignore", "unignore":
		if len(fields) != 2 {
			if explicit {
				return next, adminEffect{reply: "rejected", verb: "rejected"}, true
			}

			return next, adminEffect{}, false
		}
		nick := fields[1]
		if !validIgnoreNick(nick, botNick) {
			return next, adminEffect{reply: "rejected", verb: "rejected"}, true
		}
		index := ignoreIndex(next, nick)
		if word == "ignore" {
			if index < 0 {
				next = append(next, nick)
			}
		} else if index >= 0 {
			kept := make([]string, 0, len(next)-1)
			kept = append(kept, next[:index]...)
			kept = append(kept, next[index+1:]...)
			next = kept
		}

		return next, adminEffect{reply: formatIgnore(next), verb: word, asked: nick}, true
	default:
		return next, adminEffect{}, false
	}
}

type ignoreFileState struct {
	Nicks []string `json:"nicks"`
}

func ignoreFile(root string) string {
	return filepath.Join(root, "ignore.json")
}

func loadIgnore(root string) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	data, err := os.ReadFile(ignoreFile(root))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}

		return nil, err
	}
	var saved ignoreFileState
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(saved.Nicks))
	for _, name := range saved.Nicks {
		if validIgnoreNick(name, "") {
			names = append(names, name)
		}
	}

	return names, nil
}

func saveIgnore(root string, names []string) error {
	if root == "" {
		return errors.New("ignore list has no vault")
	}
	if names == nil {
		names = []string{}
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	payload, err := json.Marshal(ignoreFileState{Nicks: names})
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	path := ignoreFile(root)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o640); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

func applySavedIgnore(cfg *TomlConfig) error {
	if cfg == nil || cfg.VaultPath == "" {
		return nil
	}
	names, err := loadIgnore(cfg.VaultPath)
	if err != nil {
		return err
	}
	cfg.Ignored = names

	return nil
}

func (a *atomicConfig) commitIgnore(root string, names []string) error {
	if a == nil {
		return errors.New("ignore list has no config")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := saveIgnore(root, names); err != nil {
		return err
	}
	if a.cfg != nil {
		next := *a.cfg
		next.Ignored = append([]string(nil), names...)
		a.cfg = &next
	}

	return nil
}

func finishIgnore(holder *atomicConfig, vault *Vault, client *girc.Client, event girc.Event, names []string, effect adminEffect) bool {
	if effect.verb == "rejected" || effect.verb == "status" {
		infof("%s", adminBranch(effect))
		replyAdmin(client, event, effect.reply)

		return true
	}
	cfg := holder.Load()
	root := ""
	if vault != nil {
		root = vault.Root()
	} else if cfg != nil {
		root = cfg.VaultPath
	}
	if root == "" {
		infof("admin rejected")
		replyAdmin(client, event, "rejected")

		return true
	}
	if err := holder.commitIgnore(root, names); err != nil {
		errorf("%v", err)
		infof("admin rejected")
		replyAdmin(client, event, "rejected")

		return true
	}
	infof("%s", adminBranch(effect))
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
