package main

import (
	"strings"
	"sync"
	"time"

	"github.com/lrstanley/girc"
)

const nickReclaimDelay = 3 * time.Second

func wantedNick(cfg *TomlConfig) string {
	if cfg == nil {
		return ""
	}

	return strings.TrimSpace(cfg.IrcNick)
}

func liveNick(client *girc.Client, cfg *TomlConfig) string {
	if client != nil {
		if nick := strings.TrimSpace(client.GetNick()); nick != "" {
			return nick
		}
	}

	return wantedNick(cfg)
}

func nickNeedsReclaim(live, wanted string) bool {
	wanted = strings.TrimSpace(wanted)
	live = strings.TrimSpace(live)
	if wanted == "" || live == "" {
		return false
	}

	return !strings.EqualFold(live, wanted)
}

func nextNickOnCollision(live, wanted string) string {
	live = strings.TrimSpace(live)
	wanted = strings.TrimSpace(wanted)
	if live == "" {
		live = wanted
	}
	if live == "" {
		return ""
	}
	if wanted != "" && nickNeedsReclaim(live, wanted) {
		return live
	}

	return live + "_"
}

func nickFreed(event girc.Event, wanted string) bool {
	wanted = strings.TrimSpace(wanted)
	if wanted == "" || event.Source == nil {
		return false
	}
	switch event.Command {
	case girc.QUIT:
		return strings.EqualFold(event.Source.Name, wanted)
	case girc.NICK:
		return strings.EqualFold(event.Source.Name, wanted)
	default:
		return false
	}
}

type nickKeeper struct {
	mu    sync.Mutex
	timer *time.Timer
}

func (k *nickKeeper) try(client *girc.Client, wanted string) {
	if k == nil || client == nil || !client.IsConnected() {
		return
	}
	live := client.GetNick()
	if !nickNeedsReclaim(live, wanted) {
		k.stop()

		return
	}
	infof("nick reclaim from %s to %s", live, wanted)
	client.Cmd.Nick(wanted)
	k.schedule(client, wanted)
}

func (k *nickKeeper) schedule(client *girc.Client, wanted string) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.timer != nil {
		k.timer.Stop()
	}
	k.timer = time.AfterFunc(nickReclaimDelay, func() {
		k.try(client, wanted)
	})
}

func (k *nickKeeper) stop() {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.timer != nil {
		k.timer.Stop()
		k.timer = nil
	}
}
