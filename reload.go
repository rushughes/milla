package main

import (
	"errors"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
	"github.com/lrstanley/girc"
)

var (
	configPathLive string
	liveReloads    sync.Map
)

func applyRuntimeSecrets(value *TomlConfig) {
	if value == nil {
		return
	}
	if value.Apikey == "" {
		value.Apikey = os.Getenv("LUNA_API_KEY")
	}
	if value.IrcSaslPass == "" {
		value.IrcSaslPass = os.Getenv("MILLA_SASL_PASS")
	}
	if value.IdlerpgPass == "" {
		value.IdlerpgPass = os.Getenv("MILLA_IDLERPG_PASS")
	}
	if value.IdlerpgClass == "" {
		value.IdlerpgClass = os.Getenv("MILLA_IDLERPG_CLASS")
	}
	if value.BraveSearchKey == "" {
		value.BraveSearchKey = os.Getenv("BRAVE_SEARCH_API_KEY")
	}
	value.ReplyAll = envBool("MILLA_REPLY_ALL")
}

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func channelNames(cfg *TomlConfig) []string {
	if cfg == nil {
		return nil
	}
	var out []string
	for _, item := range cfg.IrcChannels {
		if len(item) > 0 && item[0] != "" {
			out = append(out, item[0])
		}
	}

	return out
}

func channelDiff(prev, next *TomlConfig) (join, part []string) {
	oldSet := map[string]struct{}{}
	for _, name := range channelNames(prev) {
		oldSet[name] = struct{}{}
	}
	newSet := map[string]struct{}{}
	for _, name := range channelNames(next) {
		newSet[name] = struct{}{}
		if _, ok := oldSet[name]; !ok {
			join = append(join, name)
		}
	}
	for name := range oldSet {
		if _, ok := newSet[name]; !ok {
			part = append(part, name)
		}
	}

	return join, part
}

func mergeLive(prev, next *TomlConfig) *TomlConfig {
	out := *next
	out.CommandsEnabled = false
	out.Plugins = nil
	if prev == nil {
		return &out
	}
	out.IrcServer = prev.IrcServer
	out.IrcPort = prev.IrcPort
	out.IrcNick = prev.IrcNick
	out.IrcSaslUser = prev.IrcSaslUser
	out.IrcSaslPass = prev.IrcSaslPass
	if out.IdlerpgPass == "" {
		out.IdlerpgPass = prev.IdlerpgPass
	}
	if out.IdlerpgClass == "" {
		out.IdlerpgClass = prev.IdlerpgClass
	}
	out.UseTLS = prev.UseTLS
	out.RequireSasl = prev.RequireSasl
	out.EnableSasl = prev.EnableSasl
	out.VaultPath = prev.VaultPath
	out.ObserveListen = prev.ObserveListen
	if out.Apikey == "" {
		out.Apikey = prev.Apikey
	}
	if out.BraveSearchKey == "" {
		out.BraveSearchKey = prev.BraveSearchKey
	}

	return &out
}

func loadIRCFile(path string) (map[string]TomlConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var config AppConfig
	if _, err := toml.Decode(string(data), &config); err != nil {
		return nil, err
	}
	for key, value := range config.Ircd {
		AddSaneDefaults(&value)
		value.CommandsEnabled = false
		value.Plugins = nil
		applyRuntimeSecrets(&value)
		value.IRCDName = key
		config.Ircd[key] = value
	}

	return config.Ircd, nil
}

func reloadIRC(path string, holder *atomicConfig, irc *girc.Client) error {
	loaded, err := loadIRCFile(path)
	if err != nil {
		return err
	}
	prev := holder.Load()
	next, ok := loaded[prev.IRCDName]
	if !ok {
		log.Printf("reload skipped, %s is not in %s", prev.IRCDName, path)

		return nil
	}
	merged := mergeLive(prev, &next)
	if err := applySavedChannels(merged); err != nil {
		errorf("channels: %v", err)
	}
	setVerboseLogging(merged.Verbose)
	join, part := channelDiff(prev, merged)
	if err := holder.storeFresh(merged); err != nil {
		errorf("sleep: %v", err)
	}
	if irc == nil || !irc.IsConnected() {
		return nil
	}
	for _, channel := range join {
		irc.Cmd.Join(channel)
	}
	for _, channel := range part {
		irc.Cmd.Part(channel)
	}
	log.Printf("reloaded %s channels join=%d part=%d model=%s", prev.IRCDName, len(join), len(part), merged.Model)

	return nil
}

type atomicConfig struct {
	mu  sync.Mutex
	cfg *TomlConfig
}

func (a *atomicConfig) Load() *TomlConfig {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.cfg
}

func (a *atomicConfig) Store(cfg *TomlConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cfg != nil && a.cfg != nil && cfg != a.cfg {
		cfg.Asleep = a.cfg.Asleep
		cfg.Ignored = append([]string(nil), a.cfg.Ignored...)
		cfg.Mirror = a.cfg.Mirror
	}
	a.cfg = cfg
}

func (a *atomicConfig) storeFresh(cfg *TomlConfig) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	var err error
	if cfg != nil {
		sleepErr := applySavedSleep(cfg)
		ignoreErr := applySavedIgnore(cfg)
		mirrorErr := applySavedMirror(cfg)
		err = errors.Join(sleepErr, ignoreErr, mirrorErr)
		if ignoreErr != nil && a.cfg != nil {
			cfg.Ignored = append([]string(nil), a.cfg.Ignored...)
		}
		if mirrorErr != nil && a.cfg != nil {
			cfg.Mirror = a.cfg.Mirror
		}
	}
	a.cfg = cfg

	return err
}
