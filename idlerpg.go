package main

import (
	"strings"
	"sync"
	"time"

	"github.com/lrstanley/girc"
)

const (
	idleLoginDelay    = 2 * time.Second
	idleLoginRetryMin = 5 * time.Second
	idleLoginRetryMax = 60 * time.Second
	idleNickWaitMax   = 20 * time.Second
)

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

func idleLoginOK(text string) bool {
	lower := strings.ToLower(text)

	return strings.Contains(lower, "logon successful") ||
		strings.Contains(lower, "already online") ||
		strings.Contains(lower, "logged back in") ||
		strings.Contains(lower, "returned from nickname") ||
		strings.Contains(lower, "is now online from nickname")
}

func idleFromBot(cfg *TomlConfig, event girc.Event) bool {
	if cfg == nil || event.Source == nil {
		return false
	}
	bot := strings.TrimSpace(cfg.IdlerpgBot)
	if bot == "" {
		return false
	}

	return strings.EqualFold(event.Source.Name, bot)
}

func idleMissingBot(cfg *TomlConfig, event girc.Event) bool {
	if cfg == nil || event.Command != girc.ERR_NOSUCHNICK || len(event.Params) < 2 {
		return false
	}
	bot := strings.TrimSpace(cfg.IdlerpgBot)
	if bot == "" {
		return false
	}

	return strings.EqualFold(event.Params[1], bot)
}

type idleKeeper struct {
	mu        sync.Mutex
	loggedIn  bool
	waiting   bool
	attempts  int
	waitSince time.Time
	timer     *time.Timer
	send      func(target, text string)
	ready     func() bool
	inGame    func() bool
	live      func() string
	wanted    func() string
	config    func() *TomlConfig
}

func newIdleKeeper(client *girc.Client, holder *atomicConfig) *idleKeeper {
	return &idleKeeper{
		send: func(target, text string) {
			if client != nil && client.IsConnected() {
				client.Cmd.Message(target, text)
			}
		},
		ready: func() bool {
			return client != nil && client.IsConnected()
		},
		inGame: func() bool {
			if client == nil || holder == nil {
				return false
			}
			cfg := holder.Load()
			if cfg == nil {
				return false
			}
			return client.IsInChannel(cfg.IdlerpgChannel)
		},
		live: func() string {
			if holder == nil {
				return liveNick(client, nil)
			}

			return liveNick(client, holder.Load())
		},
		wanted: func() string {
			if holder == nil {
				return ""
			}

			return wantedNick(holder.Load())
		},
		config: func() *TomlConfig {
			if holder == nil {
				return nil
			}

			return holder.Load()
		},
	}
}

func (k *idleKeeper) request(reason string) {
	if k == nil {
		return
	}
	cfg := k.cfg()
	if _, _, ok := idleLoginLine(cfg); !ok {
		return
	}
	k.mu.Lock()
	k.loggedIn = false
	k.waiting = true
	if k.waitSince.IsZero() {
		k.waitSince = time.Now()
	}
	k.mu.Unlock()
	infof("idle login requested reason=%s", reason)
	k.schedule(idleLoginDelay)
}

func (k *idleKeeper) noteSuccess(text string) {
	if k == nil || !idleLoginOK(text) {
		return
	}
	k.mu.Lock()
	k.loggedIn = true
	k.waiting = false
	k.attempts = 0
	k.waitSince = time.Time{}
	if k.timer != nil {
		k.timer.Stop()
		k.timer = nil
	}
	k.mu.Unlock()
	infof("idle login ok")
}

func (k *idleKeeper) noteOffline() {
	if k == nil {
		return
	}
	k.mu.Lock()
	k.loggedIn = false
	k.mu.Unlock()
	k.request("idlebot offline")
}

func (k *idleKeeper) logged() bool {
	if k == nil {
		return false
	}
	k.mu.Lock()
	defer k.mu.Unlock()

	return k.loggedIn
}

func (k *idleKeeper) cfg() *TomlConfig {
	if k == nil || k.config == nil {
		return nil
	}

	return k.config()
}

func (k *idleKeeper) schedule(delay time.Duration) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.timer != nil {
		k.timer.Stop()
	}
	k.timer = time.AfterFunc(delay, k.attempt)
}

func (k *idleKeeper) attempt() {
	if k == nil {
		return
	}
	if k.ready != nil && !k.ready() {
		return
	}
	k.mu.Lock()
	if k.loggedIn || !k.waiting {
		k.mu.Unlock()

		return
	}
	waited := time.Duration(0)
	if !k.waitSince.IsZero() {
		waited = time.Since(k.waitSince)
	}
	k.mu.Unlock()

	if k.inGame != nil && !k.inGame() {
		k.schedule(idleLoginRetryMin)

		return
	}
	live, wanted := "", ""
	if k.live != nil {
		live = k.live()
	}
	if k.wanted != nil {
		wanted = k.wanted()
	}
	if nickNeedsReclaim(live, wanted) && waited < idleNickWaitMax {
		k.schedule(nickReclaimDelay)

		return
	}

	cfg := k.cfg()
	target, login, ok := idleLoginLine(cfg)
	if !ok {
		return
	}
	if k.send != nil {
		k.send(target, login)
	}
	k.mu.Lock()
	k.attempts++
	attempt := k.attempts
	k.mu.Unlock()
	infof("idle login sent attempt=%d", attempt)
	k.schedule(idleRetryDelay(attempt))
}

func idleRetryDelay(attempt int) time.Duration {
	delay := idleLoginRetryMin
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= idleLoginRetryMax {
			return idleLoginRetryMax
		}
	}

	return delay
}

func scheduleIdleLogin(client *girc.Client, cfg *TomlConfig, channel string) {
	if client == nil || !gameChannel(cfg, channel) {
		return
	}
	keeper := newIdleKeeper(client, nil)
	keeper.config = func() *TomlConfig { return cfg }
	keeper.inGame = func() bool { return true }
	keeper.live = func() string { return liveNick(client, cfg) }
	keeper.wanted = func() string { return wantedNick(cfg) }
	keeper.request("join")
}
