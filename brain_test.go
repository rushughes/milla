package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lrstanley/girc"
)

func testConfig() *TomlConfig {
	cfg := &TomlConfig{IrcNick: "milla", AllowedAccount: "idimmu@potato.com"}
	AddSaneDefaults(cfg)
	cfg.CommandsEnabled = false
	cfg.AdminOnly = true
	cfg.Admins = nil

	return cfg
}

func priv(target, nick, account, text string) girc.Event {
	ev := girc.Event{
		Command: "PRIVMSG",
		Params:  []string{target, text},
		Source:  &girc.Source{Name: nick},
	}
	if account != "" {
		ev.Tags = girc.Tags{"account": account}
	}

	return ev
}

func TestCommandLatchDoesNotMutateConfig(t *testing.T) {
	cfg := testConfig()
	cfg.CommandsEnabled = false
	ev := priv("#wdma", "idimmu", "idimmu@potato.com", "milla: /set IrcNick pwned")
	runCommand(nil, ev, cfg)
	if cfg.IrcNick != "milla" {
		t.Fatalf("nick changed to %s", cfg.IrcNick)
	}
	if _, ok := chatTurn(cfg, nil, ev); ok {
		t.Fatal("channel command produced a chat turn")
	}
}

func TestChannelAddressIsSilent(t *testing.T) {
	cfg := testConfig()
	ev := priv("#wdma", "someone", "someone", "milla: hello")
	if _, ok := chatTurn(cfg, nil, ev); ok {
		t.Fatal("channel chat was accepted")
	}
}

func TestDMRequiresAccount(t *testing.T) {
	cfg := testConfig()
	cases := []struct {
		name    string
		event   girc.Event
		allowed bool
	}{
		{"right account", priv("milla", "notthesame", "idimmu@potato.com", "hello"), true},
		{"nick only", priv("milla", "idimmu", "", "hello"), false},
		{"other account", priv("milla", "idimmu", "other@potato.com", "hello"), false},
	}
	for _, tc := range cases {
		_, ok := chatTurn(cfg, nil, tc.event)
		if ok != tc.allowed {
			t.Fatalf("%s: got %v", tc.name, ok)
		}
	}
}

func TestIRCInjectionStaysInLines(t *testing.T) {
	lines := sanitizeIRCReply("hello\r\nPRIVMSG #wdma :pwned\x00\nthird")
	if len(lines) != 3 {
		t.Fatalf("lines: %#v", lines)
	}
	joined := strings.Join(lines, "")
	if strings.ContainsAny(joined, "\r\n\x00") {
		t.Fatalf("control characters survived: %#v", lines)
	}
	more := sanitizeIRCReply(strings.Repeat("line\n", 20))
	if len(more) != maxIRCLines {
		t.Fatalf("cap = %d", len(more))
	}
}

func TestWindowOverlapAndBudget(t *testing.T) {
	cfg := &TomlConfig{}
	AddSaneDefaults(cfg)
	for _, size := range cfg.ContextWindows {
		if !windowFits(size, cfg.ContextReserve, cfg.ModelContext) {
			t.Fatalf("window %d does not fit", size)
		}
	}
	costs := make([]int, 40)
	for i := range costs {
		costs[i] = 1
	}
	spans, err := windowsFromCosts(costs, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) < 2 {
		t.Fatal(spans)
	}
	if got := overlapTokens(costs, spans[0], spans[1]); got < 2 {
		t.Fatalf("overlap %d", got)
	}
	last := spans[len(spans)-1]
	if last.To != len(costs) {
		t.Fatalf("tail does not cover the log: %+v", last)
	}
}

func TestChooseLargestValidWindow(t *testing.T) {
	got := chooseWindow(map[int]bool{8192: true, 32768: true, 65536: false}, []int{8192, 32768, 65536})
	if got != 32768 {
		t.Fatalf("chose %d", got)
	}
}

func TestFetchDeniesPrivateAndInternalNames(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "10.1.1.1", "192.168.1.5", "169.254.169.254", "100.64.0.1", "::1"} {
		if err := classifyIP(net.ParseIP(ip)); err == nil {
			t.Fatalf("allowed %s", ip)
		}
	}
	if err := classifyIP(net.ParseIP("1.1.1.1")); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"luna.vivabikini.com", "localhost", "irc.fakedoor.store", "aria.local"} {
		if !hostDenied(host) {
			t.Fatalf("allowed %s", host)
		}
	}
	lookup := func(host string) ([]net.IP, error) {
		switch host {
		case "example.com":
			return []net.IP{net.ParseIP("1.1.1.1")}, nil
		case "redir.example":
			return []net.IP{net.ParseIP("169.254.169.254")}, nil
		default:
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		}
	}
	if err := checkFetchURL("http://example.com/a", lookup); err != nil {
		t.Fatal(err)
	}
	if err := checkFetchURL("http://redir.example/a", lookup); err == nil {
		t.Fatal("redirect target was allowed")
	}
	if err := checkFetchURL("file:///etc/passwd", lookup); err == nil {
		t.Fatal("file url allowed")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("secret"))
	}))
	defer srv.Close()
	if _, err := SafeFetch(context.Background(), srv.URL); err == nil {
		t.Fatal("loopback fetch succeeded")
	}
}

func TestPathTraversalNick(t *testing.T) {
	dir := t.TempDir()
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	for _, nick := range []string{"../../etc/passwd", "..", "../", `..\windows`, ""} {
		path, err := vault.personPath(nick)
		if err != nil {
			continue
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("%q escaped to %s", nick, path)
		}
		if filepath.Base(filepath.Dir(path)) != "people" {
			t.Fatalf("%q wrote outside people: %s", nick, path)
		}
	}
	path, err := vault.personPath("Atroos")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, dir+string(os.PathSeparator)) {
		t.Fatal(path)
	}
}

func TestWeechatIngestCoversEveryNickAndLine(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "irc.wdma.#chill.weechatlog")
	body := strings.Join([]string{
		"2025-04-25 08:05:56\t<--\tAtroos (none@wdma.biz) has quit (Ping timeout: 180 seconds)",
		"2025-04-25 08:10:30\t~slk\twe are doing computer use",
		"2025-04-25 12:10:17\t-->\twinglele (toilet@example.test) has joined #chill",
		"2025-04-25 12:44:04\t&Belgarath\tI bet she happily eats that",
		"2025-04-25 13:40:16\t--\tMode #chill [+o sotek] by ChanServ",
		"2025-04-25 14:00:00\t--\tslk is now known as slk2",
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(dir, "vault")
	manifest, err := ingestWeechat(vault, []string{logPath})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Lines != 6 {
		t.Fatalf("lines %d", manifest.Lines)
	}
	if err := reviewVault(vault, []string{logPath}); err != nil {
		t.Fatal(err)
	}
	for _, nick := range []string{"atroos", "slk", "winglele", "belgarath", "sotek", "slk2"} {
		if _, err := os.Stat(filepath.Join(vault, "people", nick+".md")); err != nil {
			t.Fatal(nick, err)
		}
	}
	cp, err := readCheckpoint(vault)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Done || cp.Line != 0 || len(cp.Files) == 0 {
		t.Fatalf("checkpoint %+v", cp)
	}
}

func TestObservationRequiresEvidence(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs", "chill"), 0o750); err != nil {
		t.Fatal(err)
	}
	cited := filepath.Join(dir, "logs", "chill", "2025-04-25.md")
	line := "2025-04-25 08:10:30\tslk\twe are doing computer use"
	if err := os.WriteFile(cited, []byte(line+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	lines := []string{line}
	span := lineSpan{From: 0, To: 1}
	good := observation{Nick: "slk", Claim: "talked about computer use", Confidence: "stated", Evidence: "computer use", Source: "logs/chill/2025-04-25.md:1"}
	if !keepObservation(dir, lines, span, good) {
		t.Fatal("expected keep")
	}
	wrongSpeaker := good
	wrongSpeaker.Nick = "Belgarath"
	if keepObservation(dir, lines, span, wrongSpeaker) {
		t.Fatal("another speaker's line kept")
	}
	wrongNumber := good
	wrongNumber.Claim = "has 14 computers"
	if keepObservation(dir, lines, span, wrongNumber) {
		t.Fatal("number missing from the quote was kept")
	}
	bad := good
	bad.Evidence = "lives in paris"
	if keepObservation(dir, lines, span, bad) {
		t.Fatal("unsupported claim kept")
	}
	missing := good
	missing.Source = "logs/chill/2025-04-25.md:9"
	if keepObservation(dir, lines, span, missing) {
		t.Fatal("missing line kept")
	}
}

func TestRunWindowsCoversTheSlice(t *testing.T) {
	dir := t.TempDir()
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		line := weechatLine{Time: time.Date(2025, 4, 25, 8, 0, 0, 0, time.UTC), Kind: "msg", Nick: "slk", Text: "computer use", Raw: "slk computer use"}
		if err := vault.record("#chill", line); err != nil {
			t.Fatal(err)
		}
	}
	if err := vault.FlushPeople(nil); err != nil {
		t.Fatal(err)
	}
	vault.Close()

	lines := []string{"slk computer use", "slk computer use", "slk computer use", "slk computer use", "slk computer use", "slk computer use"}
	costs := []int{1, 1, 1, 1, 1, 1}
	citations := []string{
		"logs/chill/2025-04-25.md:1",
		"logs/chill/2025-04-25.md:2",
		"logs/chill/2025-04-25.md:3",
		"logs/chill/2025-04-25.md:4",
		"logs/chill/2025-04-25.md:5",
		"logs/chill/2025-04-25.md:6",
	}
	seen := map[int]bool{}
	chat := func(_ context.Context, _, user string) (string, error) {
		for i := range lines {
			if strings.Contains(user, citations[i]) {
				seen[i] = true
			}
		}
		return `{"observations":[{"nick":"slk","claim":"said computer use","confidence":"stated","evidence":"computer use","source":"logs/chill/2025-04-25.md:1"}]}`, nil
	}
	if _, err := runWindows(context.Background(), dir, lines, costs, 4, 1, citations, chat); err != nil {
		t.Fatal(err)
	}
	for i := range lines {
		if !seen[i] {
			t.Fatalf("line %d was not sent", i)
		}
	}
}

func TestKnowledgePrecedesTheCensus(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs", "naschat"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "people"), 0o750); err != nil {
		t.Fatal(err)
	}
	logBody := strings.Join([]string{
		"2026-11-24 13:15:21\t@jwnin\tthe daughter is texting me xmas gift ideas",
		"2026-11-24 13:30:55\t&Belgarath\tMind you, she is only 14",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "logs", "naschat", "2026-11-24.md"), []byte(logBody), 0o640); err != nil {
		t.Fatal(err)
	}
	note := "" +
		"---\ntype: person\nai-first: true\nidentity: nick-only\n---\n\n" +
		"## For future agent\n\nNick-only historic record.\n\n" +
		"## Observations\n\n- stated: 1 joins, 0 quits, 0 mode lines (confidence: stated)\n\n" +
		"## Inferences\n\nNone yet.\n"
	for _, name := range []string{"jwnin.md", "belgarath.md"} {
		if err := os.WriteFile(filepath.Join(dir, "people", name), []byte(note), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	facts := []observation{
		{Nick: "jwnin", Claim: "Has a daughter who was texting him gift ideas.", Confidence: "stated", Evidence: "the daughter is texting me xmas gift ideas", Source: "logs/naschat/2026-11-24.md:1"},
		{Nick: "Belgarath", Claim: "That daughter was 14 on 2026-11-24.", Confidence: "stated", Evidence: "she is only 14", Source: "logs/naschat/2026-11-24.md:2"},
		{Nick: "jwnin", Claim: "His daughter is around 18.", Confidence: "medium", Evidence: "not in the log", Source: "logs/naschat/2026-11-24.md:1"},
		{Nick: "jwnin", Claim: "Implied this is about his daughter.", Confidence: "medium", Evidence: "the daughter is texting me", Source: "logs/naschat/2026-11-24.md:1"},
	}
	kept, err := remember(dir, nil, lineSpan{}, facts)
	if err != nil {
		t.Fatal(err)
	}
	if kept != 3 {
		t.Fatalf("kept %d", kept)
	}
	jwnin, err := os.ReadFile(filepath.Join(dir, "people", "jwnin.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(jwnin)
	know := strings.Index(text, "\n## Knowledge\n")
	obs := strings.Index(text, "\n## Observations\n")
	if know < 0 || obs < 0 || know > obs {
		t.Fatalf("knowledge should lead the note:\n%s", text)
	}
	if !strings.Contains(text, "gift ideas") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "about his daughter") {
		t.Fatal(text)
	}
	if strings.Contains(text, "not in the log") {
		t.Fatal("unsupported fact kept")
	}
	inf := text[strings.Index(text, "\n## Inferences\n"):strings.Index(text, "\n## Observations\n")]
	if !strings.Contains(inf, "about his daughter") || strings.Contains(inf, "gift ideas") {
		t.Fatalf("inferences:\n%s", inf)
	}
	if _, err := remember(dir, nil, lineSpan{}, facts[:1]); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(filepath.Join(dir, "people", "jwnin.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(again), "Has a daughter who was texting him gift ideas.") != 1 {
		t.Fatalf("duplicate fact:\n%s", again)
	}
	bel, err := os.ReadFile(filepath.Join(dir, "people", "belgarath.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bel), "was 14 on 2026-11-24") {
		t.Fatal(string(bel))
	}
	v, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	line := weechatLine{
		Time: time.Date(2026, 11, 24, 15, 0, 0, 0, time.UTC),
		Kind: "msg", Nick: "jwnin", Text: "still here",
		Raw: "2026-11-24 15:00:00\t@jwnin\tstill here",
	}
	if err := v.record("#naschat", line); err != nil {
		t.Fatal(err)
	}
	rewritten, err := os.ReadFile(filepath.Join(dir, "people", "jwnin.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rewritten), "gift ideas") {
		t.Fatal("rewriting the person note dropped knowledge")
	}
}

func TestSalvageTruncatedObservations(t *testing.T) {
	raw := `{"observations":[{"nick":"slk","claim":"Likes tea.","confidence":"stated","evidence":"likes tea","source":"logs/chill/2025-04-25.md:1"},{"nick":"slk","claim":"cut`
	found, parsed := decodeObservations(raw)
	if parsed || len(found) != 1 || found[0].Claim != "Likes tea." {
		t.Fatalf("parsed %v %+v", parsed, found)
	}
}

func TestEnrichCoversEveryDayAndResumes(t *testing.T) {
	dir := t.TempDir()
	day1 := "logs/chill/2025-04-25.md"
	day2 := "logs/chill/2025-04-26.md"
	for _, rel := range []string{day1, day2} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(day1)), []byte("2025-04-25 08:00:00\tslk\tlikes tea\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(day2)), []byte("2025-04-26 08:00:00\tslk\tlikes rain\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "people"), 0o750); err != nil {
		t.Fatal(err)
	}
	note := "---\ntype: person\nai-first: true\nidentity: nick-only\n---\n\n## For future agent\n\nIndex.\n\n## Observations\n\n- stated: 0 joins, 0 quits, 0 mode lines (confidence: stated)\n\n## Inferences\n\nNone yet.\n"
	if err := os.WriteFile(filepath.Join(dir, "people", "slk.md"), []byte(note), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckpoint(dir, lunaCheckpoint{
		Window: 100, Overlap: 0.15,
		Files:     []string{day1, day2},
		FileIndex: 0, Line: 1,
	}); err != nil {
		t.Fatal(err)
	}
	var seen string
	chat := func(_ context.Context, _, user string) (string, error) {
		seen += user
		return `{"observations":[]}`, nil
	}
	if err := enrichVault(context.Background(), dir, enrichOptions{Window: 100, Overlap: 0.15, Ratio: 1}, chat); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seen, "likes tea") {
		t.Fatal("resumed over a finished line")
	}
	if !strings.Contains(seen, "likes rain") || !strings.Contains(seen, day2+":1") {
		t.Fatal(seen)
	}
	cp, err := readCheckpoint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cp.Done {
		t.Fatalf("checkpoint %+v", cp)
	}

	if err := os.Remove(filepath.Join(dir, "luna-checkpoint.json")); err != nil {
		t.Fatal(err)
	}
	seen = ""
	chat = func(_ context.Context, _, user string) (string, error) {
		seen += user
		if strings.Contains(user, "likes tea") {
			return `{"observations":[{"nick":"slk","claim":"Likes tea.","confidence":"stated","evidence":"likes tea","source":"logs/chill/2025-04-25.md:1"}]}`, nil
		}
		return `{"observations":[]}`, nil
	}
	if err := enrichVault(context.Background(), dir, enrichOptions{Window: 100, Overlap: 0.15, Ratio: 1}, chat); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen, "likes tea") || !strings.Contains(seen, "likes rain") {
		t.Fatal(seen)
	}
	body, err := os.ReadFile(filepath.Join(dir, "people", "slk.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "Likes tea.") {
		t.Fatal(string(body))
	}
}

func TestLimitObservationsSpreadsSpeakers(t *testing.T) {
	var list []observation
	for i := 0; i < 8; i++ {
		list = append(list, observation{Nick: "idimmu", Claim: fmt.Sprintf("house fact %d", i)})
	}
	list = append(list,
		observation{Nick: "lastdictator", Claim: "Stocks are her income."},
		observation{Nick: "lastdictator", Claim: "Stocks are her income."},
		observation{Nick: "lastdictator", Claim: "She used to renovate houses."},
	)
	got := limitObservations(list)
	counts := map[string]int{}
	for _, obs := range got {
		counts[obs.Nick]++
	}
	if counts["idimmu"] != 4 || counts["lastdictator"] != 2 {
		t.Fatalf("counts %v from %+v", counts, got)
	}
}

func TestMissedSpeakerGetsAFollowUp(t *testing.T) {
	dir := t.TempDir()
	rel := "logs/naschat/2026-11-12.md"
	body := strings.Join([]string{
		"2026-11-12 14:55:13\t@idimmu\ti am very bad at selling stocks",
		"2026-11-12 14:55:36\t@idimmu\twhich is why i mostly buy the index",
		"2026-11-12 14:56:05\t@idimmu\ti am still holding nike",
		"2026-11-12 14:56:09\t@idimmu\twhich ironically is a similar problem",
		"2026-11-12 15:02:00\tlastdictator\tWhy are you buying popular brand stocks",
		"2026-11-12 15:02:40\tlastdictator\tNot a good reason to buy a stock",
		"2026-11-12 15:09:29\tlastdictator\tbut stocks have kinda stuck and i'm good at them so",
		"2026-11-12 17:10:47\tlastdictator\tyeah since 2020",
	}, "\n") + "\n"
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	calls := 0
	chat := func(_ context.Context, system, user string) (string, error) {
		calls++
		if calls == 1 {
			if !strings.Contains(system, "Cover every nick") {
				t.Fatalf("prompt %s", system)
			}
			return `{"observations":[{"nick":"idimmu","claim":"Is bad at selling stocks.","confidence":"stated","evidence":"i am very bad at selling stocks","source":"logs/naschat/2026-11-12.md:1"}]}`, nil
		}
		if !strings.Contains(system, "earlier pass missed") {
			t.Fatalf("follow-up prompt %s", system)
		}
		if !strings.Contains(user, "lastdictator") || !strings.Contains(user, "stocks have kinda stuck") || strings.Contains(user, "i am still holding nike") {
			t.Fatalf("follow-up window:\n%s", user)
		}
		return `{"observations":[{"nick":"lastdictator","claim":"Stocks have stuck and she is good at them.","confidence":"stated","evidence":"stocks have kinda stuck","source":"logs/naschat/2026-11-12.md:7"}]}`, nil
	}
	kept, err := oneWindow(context.Background(), dir, rel, lines, lineSpan{From: 0, To: len(lines)}, chat)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || kept != 2 {
		t.Fatalf("calls %d kept %d", calls, kept)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "knowledge.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "lastdictator") || !strings.Contains(string(raw), "good at them") {
		t.Fatal(string(raw))
	}
}

func TestTitleBotDoesNotForceAFollowUp(t *testing.T) {
	lines := []string{
		"2026-11-12 14:55:13\t@idimmu\ti am very bad at selling stocks",
		"2026-11-12 14:55:20\t+joi\tTitle: a long page title about markets",
		"2026-11-12 14:55:21\t+joi\thttps://example.com/stocks",
		"2026-11-12 14:55:22\t+joi\tTitle: another long page title about markets",
		"2026-11-12 14:55:23\t+joi\tTitle: third long page title about markets",
	}
	kept := []observation{{Nick: "idimmu", Claim: "Is bad at selling stocks.", Confidence: "stated", Evidence: "selling stocks", Source: "logs/naschat/2026-11-12.md:1"}}
	if missed := speakersNeedingFacts(lines, lineSpan{From: 0, To: len(lines)}, kept); len(missed) != 0 {
		t.Fatalf("missed %v", missed)
	}
	joins := []string{
		"2026-11-12 00:06:21\t-->\tStitch (Stitch@in.time) has joined #naschat",
		"2026-11-12 01:40:21\t<--\tStitch (Stitch@in.time) has quit (Ping timeout: 180 seconds)",
		"2026-11-12 01:46:04\t-->\tStitch (Stitch@in.time) has joined #naschat",
		"2026-11-12 07:01:07\t-->\treves_ (reves@is.a.bum) has joined #naschat",
	}
	if missed := speakersNeedingFacts(joins, lineSpan{From: 0, To: len(joins)}, nil); len(missed) != 0 {
		t.Fatalf("joins missed %v", missed)
	}
}

func TestBackfillRereadsFinishedFilesWithoutMovingTheCheckpoint(t *testing.T) {
	dir := t.TempDir()
	day1 := "logs/chill/2025-04-25.md"
	day2 := "logs/chill/2025-04-26.md"
	for _, rel := range []string{day1, day2} {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(day1)), []byte("2025-04-25 08:00:00\tslk\tlikes tea\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(day2)), []byte("2025-04-26 08:00:00\tslk\tlikes rain\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := writeCheckpoint(dir, lunaCheckpoint{
		Window: 100, Overlap: 0.15,
		Files:     []string{day1, day2},
		FileIndex: 1, Line: 0,
	}); err != nil {
		t.Fatal(err)
	}
	var seen string
	chat := func(_ context.Context, _, user string) (string, error) {
		seen += user
		return `{"observations":[]}`, nil
	}
	opt := enrichOptions{Window: 100, Overlap: 0.15, Ratio: 1, Backfill: true, MaxWindows: 5}
	if err := backfillParsed(context.Background(), dir, opt, chat); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen, "likes tea") || strings.Contains(seen, "likes rain") {
		t.Fatal(seen)
	}
	cp, err := readCheckpoint(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cp.FileIndex != 1 || cp.Line != 0 || cp.Done {
		t.Fatalf("checkpoint moved %+v", cp)
	}
	cur, err := readBackfill(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !cur.Done {
		t.Fatalf("backfill %+v", cur)
	}
}

func TestCelebrityReferenceCorrectsTheSpelling(t *testing.T) {
	lines := []string{
		"2026-11-24 18:35:43\t@idimmu\tthe only person who should be running an insecure operating system attached to a webcam and the internet is probably scarlett johanson",
		"2026-11-24 18:35:48\t@idimmu\tmaybe also ana de armas",
		"2026-11-24 18:35:59\t@idimmu\t(definitely also)",
		"2025-08-11 00:37:24\ttragick\tmy cat scarlet went to korea",
		"2026-03-24 18:34:52\tjbo\tthe scarlet letter",
	}
	mentions := celebrityMentions("logs/naschat/2026-11-24.md", lines)
	if len(mentions) != 2 {
		t.Fatalf("mentions %+v", mentions)
	}
	got := map[string]celebrityMention{}
	for _, mention := range mentions {
		got[mention.Canonical] = mention
		if mention.Nick != "idimmu" || !mention.Liking {
			t.Fatalf("%+v", mention)
		}
	}
	if got["Scarlett Johansson"].Alias != "scarlett johanson" {
		t.Fatalf("%+v", got["Scarlett Johansson"])
	}
	if got["Ana de Armas"].Alias != "ana de armas" {
		t.Fatalf("%+v", got["Ana de Armas"])
	}
}
