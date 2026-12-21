package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/lrstanley/girc"
)

const mirrorLines = 4

type mirrorState struct {
	On bool `json:"on"`
}

func mirrorFile(root string) string {
	return filepath.Join(root, "mirror.json")
}

func loadMirror(root string) (bool, error) {
	if root == "" {
		return false, nil
	}
	data, err := os.ReadFile(mirrorFile(root))
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}

		return false, err
	}
	var saved mirrorState
	if err := json.Unmarshal(data, &saved); err != nil {
		return false, err
	}

	return saved.On, nil
}

func saveMirror(root string, on bool) error {
	if root == "" {
		return errors.New("mirror state has no vault")
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	payload, err := json.Marshal(mirrorState{On: on})
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	path := mirrorFile(root)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o640); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

func applySavedMirror(cfg *TomlConfig) error {
	if cfg == nil || cfg.VaultPath == "" {
		return nil
	}
	on, err := loadMirror(cfg.VaultPath)
	if err != nil {
		return err
	}
	cfg.Mirror = on

	return nil
}

func (a *atomicConfig) commitMirror(root string, on bool) error {
	if a == nil {
		return errors.New("mirror state has no config")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := saveMirror(root, on); err != nil {
		return err
	}
	if a.cfg != nil {
		next := *a.cfg
		next.Mirror = on
		a.cfg = &next
	}

	return nil
}

func mirrorCommand(line string) (adminEffect, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return adminEffect{}, false
	}
	word, explicit := commandWord(fields[0])
	if word != "mirror" {
		return adminEffect{}, false
	}
	if len(fields) == 1 {
		return adminEffect{verb: "mirror"}, true
	}
	if len(fields) != 2 {
		if explicit {
			return adminEffect{reply: "rejected", verb: "rejected"}, true
		}

		return adminEffect{}, false
	}
	switch strings.ToLower(fields[1]) {
	case "on", "off":
		return adminEffect{verb: "mirror", asked: strings.ToLower(fields[1])}, true
	default:
		return adminEffect{reply: "rejected", verb: "rejected"}, true
	}
}

func formatMirror(on bool) string {
	if on {
		return "mirror: on"
	}

	return "mirror: off"
}

func finishMirror(holder *atomicConfig, vault *Vault, client *girc.Client, event girc.Event, effect adminEffect) bool {
	cfg := holder.Load()
	if effect.asked == "" {
		replyAdmin(client, event, formatMirror(cfg != nil && cfg.Mirror))
		infof("admin mirror")

		return true
	}
	root := ""
	if vault != nil {
		root = vault.Root()
	} else if cfg != nil {
		root = cfg.VaultPath
	}
	on := effect.asked == "on"
	if err := holder.commitMirror(root, on); err != nil {
		errorf("%v", err)
		infof("admin rejected")
		replyAdmin(client, event, "rejected")

		return true
	}
	infof("admin mirror=%s", effect.asked)
	replyAdmin(client, event, formatMirror(on))

	return true
}

func operatorNick(cfg *TomlConfig) string {
	if cfg == nil || strings.TrimSpace(cfg.OperatorNick) == "" {
		return "idimmu"
	}

	return strings.TrimSpace(cfg.OperatorNick)
}

func skipMirror(cfg *TomlConfig, event girc.Event, speaker string) bool {
	if cfg == nil || !cfg.Mirror {
		return true
	}
	if senderAllowed(cfg, event) {
		return true
	}
	if cfg.IdlerpgBot != "" && strings.EqualFold(speaker, cfg.IdlerpgBot) {
		return true
	}
	if strings.EqualFold(speaker, operatorNick(cfg)) {
		return true
	}

	return false
}

var sendOperatorPM = func(client *girc.Client, nick, text string) {
	if client == nil || !client.IsConnected() || nick == "" || strings.TrimSpace(text) == "" {
		return
	}
	client.Cmd.Message(nick, text)
}

func mirrorTrigger(cfg *TomlConfig, client *girc.Client, event girc.Event, place, speaker, trigger, response string) {
	if skipMirror(cfg, event, speaker) {
		return
	}
	kind := "channel"
	if privatePlace(place) {
		kind = "pm"
	}
	lines := []string{
		kind + " " + place + " " + speaker + ": " + strings.TrimSpace(trigger),
	}
	if strings.TrimSpace(response) != "" {
		lines = append(lines, "replied: "+strings.TrimSpace(response))
	}
	body := strings.Join(sanitizeIRCReply(strings.Join(lines, "\n")), "\n")
	out := sanitizeIRCReply(body)
	if len(out) > mirrorLines {
		out = out[:mirrorLines]
	}
	nick := operatorNick(cfg)
	for _, line := range out {
		sendOperatorPM(client, nick, line)
	}
}
