package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lrstanley/girc"
)

const (
	taleChannel = "#chill"
	taleNick    = "skynet"
	taleSlot    = 6 * time.Hour
	taleRetry   = 15 * time.Minute

	taleUserPrompt = `Tell skynet one short tale of Sir Stats. Use only this episode. Do not add events, names, or dates that are not in it. Do not mock him. Start the first line with skynet: so he is highlighted. Two or three sentences. Invite him to answer.

Episode:
%s`
)

type taleState struct {
	Slot    string `json:"slot"`
	Episode int    `json:"episode"`
}

type taleReady struct {
	Asleep    bool
	Connected bool
	InChannel bool
	Skynet    bool
	Episodes  int
}

var (
	sirTalesOnce sync.Once
	taleLine     = taleWithLuna
)

func startSirTales(holder *atomicConfig, vault *Vault, client *girc.Client) {
	if holder == nil || vault == nil || client == nil {
		return
	}
	sirTalesOnce.Do(func() {
		go sirTaleLoop(holder, vault, client)
	})
}

func sirTaleLoop(holder *atomicConfig, vault *Vault, client *girc.Client) {
	var lastSkip string
	for {
		now := time.Now().UTC()
		slot, _, _ := currentTaleSlot(now)
		state, err := loadTaleState(vault.Root())
		if err != nil {
			errorf("%v", err)
			time.Sleep(taleHoldWait(time.Now().UTC(), false))
			continue
		}
		if taleTold(state, slot) {
			lastSkip = ""
			time.Sleep(taleHoldWait(time.Now().UTC(), true))
			continue
		}
		cfg := holder.Load()
		episodes := sirStatsEpisodes(vault.Root())
		reason := taleSkipReason(taleReadyNow(cfg, client, len(episodes)))
		if reason != "" {
			lastSkip = taleSkipNotice(lastSkip, reason)
			time.Sleep(taleHoldWait(time.Now().UTC(), false))
			continue
		}
		episode, next := nextTaleEpisode(episodes, state.Episode)
		if err := deliverSirTale(holder, vault, client, episode, next, slot); err != nil {
			errorf("%v", err)
			lastSkip = taleSkipNotice(lastSkip, "luna")
			time.Sleep(taleHoldWait(time.Now().UTC(), false))
			continue
		}
		lastSkip = ""
	}
}

func currentTaleSlot(now time.Time) (string, time.Time, time.Time) {
	now = now.UTC()
	hour := now.Hour() / 6 * 6
	start := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, time.UTC)

	return start.Format("2006-01-02T15"), start, start.Add(taleSlot)
}

func taleTold(state taleState, slot string) bool {
	return slot != "" && state.Slot == slot
}

func taleHoldWait(now time.Time, told bool) time.Duration {
	now = now.UTC()
	_, _, end := currentTaleSlot(now)
	wait := taleRetry
	if told {
		wait = end.Sub(now)
	} else if remain := end.Sub(now); remain < wait {
		wait = remain
	}
	if wait < time.Second {
		return time.Second
	}

	return wait
}

func taleSkipReason(ready taleReady) string {
	if !ready.Connected {
		return "not connected"
	}
	if !ready.InChannel {
		return "not in channel"
	}
	if ready.Asleep {
		return "asleep"
	}
	if !ready.Skynet {
		return "skynet absent"
	}
	if ready.Episodes == 0 {
		return "no episodes"
	}

	return ""
}

func taleSkipNotice(last, reason string) string {
	if reason == "" || reason == last {
		return last
	}
	infof("sir stats tale skipped reason=%s", reason)

	return reason
}

func taleReadyNow(cfg *TomlConfig, client *girc.Client, episodes int) taleReady {
	ready := taleReady{Episodes: episodes}
	if cfg != nil {
		ready.Asleep = cfg.Asleep
	}
	if client == nil || !client.IsConnected() {
		return ready
	}
	ready.Connected = true
	ready.InChannel = client.IsInChannel(taleChannel)
	if ch := client.LookupChannel(taleChannel); ch != nil {
		ready.Skynet = ch.UserIn(taleNick)
	}

	return ready
}

func taleFile(root string) string {
	return filepath.Join(root, "sir-tale.json")
}

func loadTaleState(root string) (taleState, error) {
	if root == "" {
		return taleState{}, errors.New("tale state has no vault")
	}
	data, err := os.ReadFile(taleFile(root))
	if err != nil {
		if os.IsNotExist(err) {
			return taleState{}, nil
		}

		return taleState{}, err
	}
	var state taleState
	if err := json.Unmarshal(data, &state); err != nil {
		return taleState{}, err
	}
	if state.Episode < 0 {
		state.Episode = 0
	}

	return state, nil
}

func saveTaleState(root string, state taleState) error {
	if root == "" {
		return errors.New("tale state has no vault")
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	path := taleFile(root)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o640); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

func sirStatsEpisodes(root string) []string {
	note := sirStatsNote(root)
	if note == "" {
		return nil
	}
	var out []string
	in := false
	for _, line := range strings.Split(note, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") {
			if in {
				break
			}
			in = trim == "## Episodes"

			continue
		}
		if !in || !strings.HasPrefix(trim, "- ") {
			continue
		}
		item := strings.TrimSpace(strings.TrimPrefix(trim, "- "))
		if item != "" {
			out = append(out, item)
		}
	}

	return out
}

func nextTaleEpisode(episodes []string, index int) (string, int) {
	n := len(episodes)
	if n == 0 {
		return "", 0
	}
	index %= n
	if index < 0 {
		index += n
	}

	return episodes[index], (index + 1) % n
}

func highlightSkynet(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(text), taleNick+":") {
		return text
	}

	return taleNick + ": " + text
}

func taleWithLuna(cfg *TomlConfig, vault *Vault, episode string) (string, error) {
	if cfg == nil {
		return "", errors.New("no config")
	}
	root := cfg.VaultPath
	if vault != nil && vault.Root() != "" {
		root = vault.Root()
	}
	user := fmt.Sprintf(taleUserPrompt, strings.TrimSpace(episode))

	return lunaChat(context.Background(), cfg, replyPrompt(root, cfg.SystemPrompt), user, 256, false, cfg.Verbose)
}

func deliverSirTale(holder *atomicConfig, vault *Vault, client *girc.Client, episode string, nextIndex int, slot string) error {
	if holder == nil || vault == nil {
		return errors.New("no tale")
	}
	cfg := holder.Load()
	if cfg == nil {
		return errors.New("no config")
	}
	text, err := taleLine(cfg, vault, episode)
	if err != nil {
		return err
	}
	lines := sanitizeIRCReply(highlightSkynet(text))
	if len(lines) == 0 {
		return errors.New("empty tale")
	}
	if !strings.HasPrefix(strings.ToLower(lines[0]), taleNick+":") {
		lines[0] = highlightSkynet(lines[0])
	}
	for _, line := range lines {
		sendChannelLine(client, taleChannel, line)
	}
	nick := strings.TrimSpace(cfg.IrcNick)
	if nick == "" {
		nick = "motoko"
	}
	if err := noteSpoken(vault, taleChannel, nick, strings.Join(lines, " "), time.Now()); err != nil {
		errorf("%v", err)
	}
	if err := saveTaleState(vault.Root(), taleState{Slot: slot, Episode: nextIndex}); err != nil {
		return err
	}
	infof("sir stats tale channel=%s nick=%s", taleChannel, taleNick)

	return nil
}
