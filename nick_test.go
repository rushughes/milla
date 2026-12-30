package main

import (
	"testing"
	"time"

	"github.com/lrstanley/girc"
)

func TestNickCollisionKeepsFallbackAndAsksToReclaim(t *testing.T) {
	if got := nextNickOnCollision("motoko", "motoko"); got != "motoko_" {
		t.Fatalf("first collision = %q", got)
	}
	if got := nextNickOnCollision("motoko_", "motoko"); got != "motoko_" {
		t.Fatalf("fallback grew to %q", got)
	}
	if !nickNeedsReclaim("motoko_", "motoko") {
		t.Fatal("fallback nick did not need reclaim")
	}
	if nickNeedsReclaim("motoko", "motoko") {
		t.Fatal("wanted nick asked to reclaim")
	}
}

func TestNickFreedWhenWantedNickQuitsOrChanges(t *testing.T) {
	quit := girc.Event{Command: girc.QUIT, Source: &girc.Source{Name: "motoko"}}
	if !nickFreed(quit, "motoko") {
		t.Fatal("quit of motoko did not free the nick")
	}
	changed := girc.Event{Command: girc.NICK, Source: &girc.Source{Name: "motoko"}, Params: []string{"motoko_"}}
	if !nickFreed(changed, "motoko") {
		t.Fatal("nick change away from motoko did not free it")
	}
	other := girc.Event{Command: girc.QUIT, Source: &girc.Source{Name: "slk"}}
	if nickFreed(other, "motoko") {
		t.Fatal("another nick quitting freed motoko")
	}
}

func TestIdleLoginRetriesUntilSuccessNotice(t *testing.T) {
	cfg := testConfig()
	cfg.IrcNick = "motoko"
	cfg.IdlerpgChannel = "#idlerpg"
	cfg.IdlerpgBot = "idlebot"
	cfg.IdlerpgUser = "Motoko"
	if _, _, ok := idleLoginLine(cfg); ok {
		t.Fatal("empty password produced a login")
	}
	cfg.IdlerpgPass = "s3cret"

	var sent []string
	keeper := &idleKeeper{
		send: func(target, text string) {
			sent = append(sent, target+" "+text)
		},
		ready:  func() bool { return true },
		inGame: func() bool { return true },
		live:   func() string { return "motoko" },
		wanted: func() string { return "motoko" },
		config: func() *TomlConfig { return cfg },
	}
	keeper.request("join")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && len(sent) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if len(sent) != 1 || sent[0] != "idlebot LOGIN Motoko s3cret" {
		t.Fatalf("sent %#v", sent)
	}
	if keeper.logged() {
		t.Fatal("login counted as done before idlebot answered")
	}
	keeper.noteSuccess("Logon successful. Next level in 1 day.")
	if !keeper.logged() {
		t.Fatal("success notice did not stop login")
	}
	time.Sleep(idleLoginRetryMin + 200*time.Millisecond)
	if len(sent) != 1 {
		t.Fatalf("login retried after success: %#v", sent)
	}
}

func TestIdleLoginWaitsForWantedNick(t *testing.T) {
	cfg := testConfig()
	cfg.IrcNick = "motoko"
	cfg.IdlerpgBot = "idlebot"
	cfg.IdlerpgUser = "Motoko"
	cfg.IdlerpgPass = "s3cret"
	var sent []string
	keeper := &idleKeeper{
		send: func(target, text string) {
			sent = append(sent, target+" "+text)
		},
		ready:  func() bool { return true },
		inGame: func() bool { return true },
		live:   func() string { return "motoko_" },
		wanted: func() string { return "motoko" },
		config: func() *TomlConfig { return cfg },
	}
	keeper.request("join")
	time.Sleep(idleLoginDelay + 200*time.Millisecond)
	if len(sent) != 0 {
		t.Fatalf("login went out before nick reclaim: %#v", sent)
	}
}

func TestIdleMissingBotAndSuccessText(t *testing.T) {
	cfg := testConfig()
	cfg.IdlerpgBot = "idlebot"
	missing := girc.Event{Command: girc.ERR_NOSUCHNICK, Params: []string{"motoko", "idlebot", "No such nick"}}
	if !idleMissingBot(cfg, missing) {
		t.Fatal("401 for idlebot was ignored")
	}
	if idleMissingBot(cfg, girc.Event{Command: girc.ERR_NOSUCHNICK, Params: []string{"motoko", "skynet", "No such nick"}}) {
		t.Fatal("401 for another nick counted as idlebot")
	}
	if !idleLoginOK("Motoko, the level 41 Ghost In The Shell, has returned from nickname motoko.") {
		t.Fatal("rejoin announcement was not success")
	}
	if idleLoginOK("Wrong password.") {
		t.Fatal("a failed login counted as success")
	}
}

func TestObserveSnapshotPrefersConfiguredNickWithoutClient(t *testing.T) {
	holder := &atomicConfig{}
	holder.Store(&TomlConfig{IrcNick: "motoko", Asleep: true})
	got := observeSnapshot(holder, nil, nil)
	if got.Nick != "motoko" || got.State != "asleep" {
		t.Fatalf("%#v", got)
	}
}
