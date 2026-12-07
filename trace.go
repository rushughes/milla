package main

import (
	"fmt"
	"log"
	"strings"

	"github.com/lrstanley/girc"
)

const logBodyBytes = 2048

func logCap(s string) string {
	if len(s) <= logBodyBytes {
		return s
	}

	return trimUTF8(s, logBodyBytes) + "…"
}

func describePrivmsg(event girc.Event) string {
	target := ""
	if len(event.Params) > 0 {
		target = event.Params[0]
	}
	nick := ""
	if event.Source != nil {
		nick = event.Source.Name
	}

	place := logPlace(event)
	if place == "" {
		place = target
	}

	return fmt.Sprintf("privmsg place=%s target=%s nick=%s host=%q account=%q text=%q", place, target, nick, hostmask(event), accountFromEvent(event), event.Last())
}

func traceBranch(cfg *TomlConfig, branch string) {
	if cfg == nil || !cfg.Verbose || branch == "" {
		return
	}
	log.Print(branch)
}

func traceIncoming(cfg *TomlConfig, event girc.Event) {
	if cfg == nil || !cfg.Verbose {
		return
	}
	log.Print(describePrivmsg(event))
}

func traceDecision(cfg *TomlConfig, _ girc.Event, accepted bool) {
	if accepted {
		traceBranch(cfg, "luna")

		return
	}
	traceBranch(cfg, "ignored")
}

func traceIRCOut(cfg *TomlConfig, message string) {
	if cfg == nil || !cfg.Verbose {
		return
	}
	log.Printf("irc out %q", strings.Join(sanitizeIRCReply(message), "\n"))
}
