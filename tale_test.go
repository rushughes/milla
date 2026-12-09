package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lrstanley/girc"
)

func TestTaleSlotAndHold(t *testing.T) {
	now := time.Date(2026, 12, 9, 9, 12, 0, 0, time.UTC)
	id, start, end := currentTaleSlot(now)
	if id != "2026-12-09T06" || start.Hour() != 6 || !end.Equal(start.Add(6*time.Hour)) {
		t.Fatalf("id %s start %s end %s", id, start, end)
	}
	if got := taleHoldWait(now, true); got != 2*time.Hour+48*time.Minute {
		t.Fatal(got)
	}
	if got := taleHoldWait(now, false); got != taleRetry {
		t.Fatal(got)
	}
	late := time.Date(2026, 12, 9, 11, 50, 0, 0, time.UTC)
	if got := taleHoldWait(late, false); got != 10*time.Minute {
		t.Fatal(got)
	}
	evening := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	if id, _, _ := currentTaleSlot(evening); id != "2026-12-09T18" {
		t.Fatal(id)
	}
	midnight := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if id, _, _ := currentTaleSlot(midnight); id != "2026-12-10T00" {
		t.Fatal(id)
	}
}

func TestTaleSlotAlreadyTold(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 9, 9, 12, 0, 0, time.UTC)
	id, _, _ := currentTaleSlot(now)
	if err := saveTaleState(dir, taleState{Slot: id, Episode: 4}); err != nil {
		t.Fatal(err)
	}
	got, err := loadTaleState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !taleTold(got, id) || got.Episode != 4 {
		t.Fatalf("%#v", got)
	}
	if taleTold(got, "2026-12-09T12") {
		t.Fatal("the next slot was treated as told")
	}
	missing, err := loadTaleState(t.TempDir())
	if err != nil || taleTold(missing, id) {
		t.Fatal(err, missing)
	}
}

func TestTaleSkipsAsleepAndAbsentSkynet(t *testing.T) {
	if got := taleSkipReason(taleReady{Connected: true, InChannel: true, Asleep: true, Skynet: true, Episodes: 3}); got != "asleep" {
		t.Fatal(got)
	}
	if got := taleSkipReason(taleReady{Connected: true, InChannel: true, Skynet: false, Episodes: 3}); got != "skynet absent" {
		t.Fatal(got)
	}
	if got := taleSkipReason(taleReady{Connected: true, InChannel: true, Skynet: true, Episodes: 3}); got != "" {
		t.Fatal(got)
	}
	buf := captureBotLog(t)
	if taleSkipNotice("", "asleep") != "asleep" {
		t.Fatal("asleep was not recorded")
	}
	if taleSkipNotice("asleep", "asleep") != "asleep" {
		t.Fatal("a repeated skip changed")
	}
	if taleSkipNotice("asleep", "skynet absent") != "skynet absent" {
		t.Fatal("a new skip was dropped")
	}
	logged := buf.String()
	if strings.Count(logged, "reason=asleep") != 1 || strings.Count(logged, "reason=skynet absent") != 1 {
		t.Fatal(logged)
	}
}

func TestTaleEpisodesRotate(t *testing.T) {
	dir := t.TempDir()
	note := "---\ntype: concept\n---\n\n## Knowledge\n\n- He is a knight.\n\n## Episodes\n\n- He slew the dragon.\n- He stole fire from the gods.\n\n## Inferences\n\n- A bot said he fought hyenas.\n"
	if err := os.MkdirAll(filepath.Join(dir, "concepts"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "concepts", "sir-stats.md"), []byte(note), 0o640); err != nil {
		t.Fatal(err)
	}
	episodes := sirStatsEpisodes(dir)
	if len(episodes) != 2 || episodes[0] != "He slew the dragon." || episodes[1] != "He stole fire from the gods." {
		t.Fatal(episodes)
	}
	first, next := nextTaleEpisode(episodes, 0)
	if first != episodes[0] || next != 1 {
		t.Fatalf("%q %d", first, next)
	}
	second, wrapped := nextTaleEpisode(episodes, next)
	if second != episodes[1] || wrapped != 0 {
		t.Fatalf("%q %d", second, wrapped)
	}
	again, _ := nextTaleEpisode(episodes, wrapped)
	if again != episodes[0] {
		t.Fatal(again)
	}
}

func TestTaleDeliveryHighlightsSkynet(t *testing.T) {
	dir := t.TempDir()
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { vault.Close() })
	holder := &atomicConfig{}
	holder.Store(&TomlConfig{IrcNick: "motoko", VaultPath: dir})
	prevLine := taleLine
	prevSend := sendChannelLine
	episode := "He slew the dragon and bought peace to the lands."
	taleLine = func(*TomlConfig, *Vault, string) (string, error) {
		return episode, nil
	}
	var sent []string
	sendChannelLine = func(_ *girc.Client, channel, text string) {
		sent = append(sent, channel+"\t"+text)
	}
	t.Cleanup(func() {
		taleLine = prevLine
		sendChannelLine = prevSend
	})
	buf := captureBotLog(t)
	if err := deliverSirTale(holder, vault, nil, episode, 1, "2026-12-09T06"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != "#chill\tskynet: "+episode {
		t.Fatal(sent)
	}
	logged := buf.String()
	if !strings.Contains(logged, "sir stats tale channel=#chill nick=skynet") || strings.Contains(logged, episode) {
		t.Fatal(logged)
	}
	state, err := loadTaleState(vault.Root())
	if err != nil || state.Slot != "2026-12-09T06" || state.Episode != 1 {
		t.Fatal(err, state)
	}
	taleLine = func(*TomlConfig, *Vault, string) (string, error) {
		return "skynet: He stole fire from the gods.", nil
	}
	sent = nil
	if err := deliverSirTale(holder, vault, nil, "fire", 0, "2026-12-09T12"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != "#chill\tskynet: He stole fire from the gods." {
		t.Fatal(sent)
	}
	taleLine = func(*TomlConfig, *Vault, string) (string, error) {
		return "   ", nil
	}
	if err := deliverSirTale(holder, vault, nil, episode, 2, "2026-12-09T18"); err == nil {
		t.Fatal("an empty tale was sent")
	}
	state, err = loadTaleState(vault.Root())
	if err != nil || state.Slot != "2026-12-09T12" {
		t.Fatal(err, state)
	}
}
