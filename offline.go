package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func runOffline(args []string) int {
	if len(args) > 0 && args[0] == "apply-knowledge" {
		return applyKnowledgeCommand(args)
	}
	if len(args) > 0 && args[0] == "enrich-vault" {
		return enrichCommand(args)
	}
	if len(args) > 0 && args[0] == "catchup-weechat" {
		return catchupCommand(args)
	}
	if len(args) > 0 && args[0] == "enrich-entities" {
		return entityCommand(args)
	}
	if len(args) > 0 && args[0] == "backfill-journal" {
		return backfillJournalCommand(args)
	}
	if len(args) > 0 && args[0] == "index-celebrities" {
		return celebritiesCommand(args)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	vault := fs.String("vault", "vault", "vault directory")
	var logs stringList
	fs.Var(&logs, "log", "weechat log (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if len(logs) == 0 {
		log.Print("at least one -log is required")
		return 2
	}

	switch args[0] {
	case "ingest-weechat":
		manifest, err := ingestWeechat(*vault, logs)
		if err != nil {
			log.Print(err)
			return 1
		}
		log.Printf("ingested %d lines into %d people", manifest.Lines, manifest.People)
	case "review-vault":
		if err := reviewVault(*vault, logs); err != nil {
			log.Print(err)
			return 1
		}
		log.Print("vault matches the source logs")
	case "context-test":
		if err := writeWindowChoice(*vault); err != nil {
			log.Print(err)
			return 1
		}
		log.Print("recorded the default window; live luna comparison uses the same sizes")
	default:
		return 2
	}

	return 0
}

func writeWindowChoice(root string) error {
	cfg := &TomlConfig{}
	AddSaneDefaults(cfg)
	for _, size := range cfg.ContextWindows {
		if !windowFits(size, cfg.ContextReserve, cfg.ModelContext) {
			return fmt.Errorf("window %d does not fit", size)
		}
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return err
	}
	choice := map[string]any{
		"activeWindow": cfg.ActiveWindow,
		"windows":      cfg.ContextWindows,
		"overlap":      cfg.ContextOverlap,
		"reserve":      cfg.ContextReserve,
		"modelContext": cfg.ModelContext,
		"reason":       "default until a live luna comparison selects a larger window that still returns valid observations",
	}
	raw, err := json.MarshalIndent(choice, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(root, "context-window.json"), append(raw, '\n'), 0o640)
}

func applyKnowledgeCommand(args []string) int {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	vault := fs.String("vault", "vault", "vault directory")
	facts := fs.String("facts", "", "json file of observations")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *facts == "" {
		log.Print("-facts is required")
		return 2
	}
	raw, err := os.ReadFile(*facts)
	if err != nil {
		log.Print(err)
		return 1
	}
	var doc observationDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		log.Print(err)
		return 1
	}
	var kept, dropped []observation
	for _, obs := range doc.Observations {
		if keepObservation(*vault, nil, lineSpan{}, obs) {
			kept = append(kept, obs)
			continue
		}
		dropped = append(dropped, obs)
	}
	for _, obs := range dropped {
		log.Printf("dropped %s: evidence not on %s", obs.Nick, obs.Source)
	}
	if len(dropped) > 0 {
		return 1
	}
	if err := storeObservations(*vault, kept); err != nil {
		log.Print(err)
		return 1
	}
	log.Printf("kept %d facts", len(kept))

	return 0
}

func celebritiesCommand(args []string) int {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	vault := fs.String("vault", "vault", "vault directory")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	n, err := indexCelebrities(*vault)
	if err != nil {
		log.Print(err)
		return 1
	}
	log.Printf("indexed %d celebrity mentions", n)

	return 0
}

func enrichCommand(args []string) int {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	vault := fs.String("vault", "vault", "vault directory")
	endpoint := fs.String("endpoint", "http://luna.vivabikini.com:9931/v1", "luna openai base url")
	model := fs.String("model", "qwen3.5-9b", "luna model")
	window := fs.Int("window", 32768, "token window")
	maxWindows := fs.Int("max-windows", 0, "stop after this many windows; 0 runs until done")
	only := fs.String("only", "", "enrich this one vault log and do not move the checkpoint")
	backfill := fs.Bool("backfill", false, "reread logs the checkpoint already passed, then continue")
	daily := fs.Bool("daily", false, "enrich one UTC day's files without moving the historic checkpoint")
	day := fs.String("day", "", "UTC day for -daily, default yesterday")
	since := fs.String("since", "", "enrich closed days on or after this UTC day without moving the historic checkpoint")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	cfg := &TomlConfig{Endpoint: *endpoint, Model: *model, Apikey: os.Getenv("LUNA_API_KEY")}
	if cfg.Apikey == "" {
		log.Print("LUNA_API_KEY is empty")
		return 1
	}
	opt := enrichOptions{Window: *window, Overlap: 0.15, MaxWindows: *maxWindows, Ratio: 1.0 / 3.0, Only: *only, Backfill: *backfill}
	sample := strings.Repeat("2026-11-24 13:30:55\t&Belgarath\tMind you, she is only 14\n", 40)
	if n, err := lunaTokenCount(context.Background(), cfg, sample); err != nil {
		log.Printf("tokenizer unavailable, estimating 1 token per 3 bytes: %v", err)
	} else if n > 0 {
		opt.Ratio = float64(n) / float64(len(sample))
		log.Printf("token ratio %.4f tokens/byte", opt.Ratio)
	}
	chat := func(ctx context.Context, system, user string) (string, error) {
		return lunaComplete(ctx, cfg, system, user)
	}
	var err error
	switch {
	case *since != "" && (*daily || *backfill || *only != ""):
		log.Print("since cannot be combined with daily, backfill, or only")
		return 2
	case *since != "":
		err = enrichSince(context.Background(), *vault, *since, opt, chat)
	case *daily:
		when := *day
		if when == "" {
			when = time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
		}
		err = enrichDaily(context.Background(), *vault, when, opt, chat)
	default:
		err = enrichVault(context.Background(), *vault, opt, chat)
	}
	if err != nil {
		log.Print(err)
		return 1
	}

	return 0
}

func backfillJournalCommand(args []string) int {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	vault := fs.String("vault", "vault", "vault directory")
	nick := fs.String("nick", "motoko", "bot nick")
	gameBot := fs.String("game-bot", "idlebot", "IdleRPG bot nick to skip")
	gameChannel := fs.String("game-channel", "#idlerpg", "IdleRPG channel to skip")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	added, err := backfillJournal(*vault, *nick, *gameBot, *gameChannel)
	if err != nil {
		log.Print(err)
		return 1
	}
	log.Printf("backfilled %d journal lines", added)

	return 0
}

func catchupCommand(args []string) int {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	vault := fs.String("vault", "vault", "vault directory")
	until := fs.String("until", "", "append lines before this UTC day; default today")
	var logs stringList
	fs.Var(&logs, "log", "weechat log (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if len(logs) == 0 {
		log.Print("at least one -log is required")
		return 2
	}
	var end time.Time
	if *until != "" {
		parsed, err := time.ParseInLocation("2006-01-02", *until, time.UTC)
		if err != nil {
			log.Print(err)
			return 2
		}
		end = parsed
	}
	if _, err := catchupWeechat(*vault, logs, end); err != nil {
		log.Print(err)
		return 1
	}

	return 0
}

func entityCommand(args []string) int {
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	vault := fs.String("vault", "vault", "vault directory")
	endpoint := fs.String("endpoint", "http://luna.vivabikini.com:9931/v1", "luna openai base url")
	model := fs.String("model", "qwen3.5-9b", "luna model")
	window := fs.Int("window", 32768, "token window")
	maxWindows := fs.Int("max-windows", 0, "stop after this many windows; 0 runs until done")
	daily := fs.Bool("daily", false, "enrich one UTC day that is not on the historic entity list")
	pending := fs.Bool("pending", false, "enrich closed days that are not on the historic entity list")
	day := fs.String("day", "", "UTC day for -daily, default yesterday")
	since := fs.String("since", "", "re-enrich closed days on or after this UTC day")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *since != "" && (*daily || *pending) {
		log.Print("since cannot be combined with daily or pending")
		return 2
	}
	if *daily && *pending {
		log.Print("daily and pending cannot be combined")
		return 2
	}
	cfg := &TomlConfig{Endpoint: *endpoint, Model: *model, Apikey: os.Getenv("LUNA_API_KEY")}
	if cfg.Apikey == "" {
		log.Print("LUNA_API_KEY is empty")
		return 1
	}
	opt := enrichOptions{Window: *window, Overlap: 0.15, MaxWindows: *maxWindows, Ratio: 1.0 / 3.0}
	sample := strings.Repeat("2026-11-24 13:30:55\t&Belgarath\tMind you, she is only 14\n", 40)
	if n, err := lunaTokenCount(context.Background(), cfg, sample); err != nil {
		log.Printf("tokenizer unavailable, estimating 1 token per 3 bytes: %v", err)
	} else if n > 0 {
		opt.Ratio = float64(n) / float64(len(sample))
		log.Printf("token ratio %.4f tokens/byte", opt.Ratio)
	}
	chat := func(ctx context.Context, system, user string) (string, error) {
		return lunaComplete(ctx, cfg, system, user)
	}
	var err error
	switch {
	case *since != "":
		err = enrichEntitiesSince(context.Background(), *vault, *since, opt, chat)
	case *pending:
		err = enrichEntitiesPending(context.Background(), *vault, opt, chat)
	case *daily:
		err = enrichEntitiesDaily(context.Background(), *vault, *day, opt, chat)
	default:
		err = enrichEntities(context.Background(), *vault, opt, chat)
	}
	if err != nil {
		log.Print(err)
		return 1
	}

	return 0
}
