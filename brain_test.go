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

func from(target, nick, ident, host, account, text string) girc.Event {
	ev := priv(target, nick, account, text)
	ev.Source.Ident = ident
	ev.Source.Host = host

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

func TestIgnoredChannelIsLogged(t *testing.T) {
	buf := captureBotLog(t)
	cfg := testConfig()
	cfg.Verbose = true
	cfg.AllowedAccount = "uid[1710]"
	cfg.AllowedHost = "idimmu@potato.com"
	cfg.IrcNick = "milla"
	ev := from("#milla", "milla", "milla", "potato.com", "", "hi milla")
	_, ok := chatTurn(cfg, nil, ev)
	traceIncoming(cfg, ev)
	traceDecision(cfg, ev, ok)
	got := buf.String()
	if ok || !strings.Contains(got, "hi milla") || !strings.Contains(got, "ignored") || !strings.Contains(got, "#milla") {
		t.Fatalf("ok=%v log=%s", ok, got)
	}
}

func TestSoulPrependedToReplyPrompt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SOUL.md"), []byte("I am Milla in #milla."), 0o640); err != nil {
		t.Fatal(err)
	}
	got := replyPrompt(dir, "")
	if !strings.HasPrefix(got, "I am Milla in #milla.") || !strings.Contains(got, "nightly pass") {
		t.Fatal(got)
	}
}

func TestMissingSoulStillAnswers(t *testing.T) {
	got := replyPrompt(t.TempDir(), "")
	if !strings.Contains(got, "nightly pass") {
		t.Fatal(got)
	}
	if strings.Contains(got, "I am Milla") {
		t.Fatal(got)
	}
}

func TestHostmaskRepliesInChannelAndDM(t *testing.T) {
	cfg := testConfig()
	cfg.AllowedAccount = "uid[1710]"
	cfg.AllowedHost = "idimmu@potato.com"
	channel := from("#milla", "idimmu", "idimmu", "potato.com", "", "hi milla")
	prompt, ok := chatTurn(cfg, nil, channel)
	if !ok || prompt != "hi milla" {
		t.Fatalf("channel: %q %v", prompt, ok)
	}
	dm := from("milla", "idimmu", "idimmu", "potato.com", "", "hello")
	prompt, ok = chatTurn(cfg, nil, dm)
	if !ok || prompt != "hello" {
		t.Fatalf("dm: %q %v", prompt, ok)
	}
	other := from("#milla", "idimmu", "idimmu", "evil.example", "", "hi milla")
	if _, ok := chatTurn(cfg, nil, other); !ok {
		t.Fatal("other host was ignored")
	}
}

func TestChannelAddressIsTalk(t *testing.T) {
	cfg := testConfig()
	ev := priv("#wdma", "someone", "someone", "milla: hello")
	prompt, ok := chatTurn(cfg, nil, ev)
	if !ok || prompt != "hello" {
		t.Fatalf("%q %v", prompt, ok)
	}
}

func TestReplyAllTalksToAnyoneButOrdersStayPrivate(t *testing.T) {
	cfg := testConfig()
	cfg.IrcNick = "motoko"
	cfg.AllowedAccount = "uid[1710]"
	cfg.ReplyAll = true
	cfg.IrcChannels = [][]string{{"#milla"}}
	holder := &atomicConfig{}
	holder.Store(cfg)
	someone := priv("#chill", "belgarath", "", "motoko what do you think")
	prompt, ok := chatTurn(cfg, nil, someone)
	if !ok || prompt != "motoko what do you think" {
		t.Fatalf("channel: %q %v", prompt, ok)
	}
	dm := priv("motoko", "belgarath", "", "hello")
	if _, ok := chatTurn(cfg, nil, dm); !ok {
		t.Fatal("dm from someone else was ignored")
	}
	order := priv("motoko", "belgarath", "", "join: #chill")
	if dispatchAdmin(holder, nil, nil, order) {
		t.Fatal("someone else joined a channel")
	}
	self := priv("#chill", "motoko", "", "hello")
	if _, ok := chatTurn(cfg, nil, self); ok {
		t.Fatal("she answered herself")
	}
	cfg.ReplyAll = false
	if _, ok := chatTurn(cfg, nil, someone); !ok {
		t.Fatal("talk was refused with the flag off")
	}
	admin := priv("motoko", "idimmu", "uid[1710]", "join: #chill")
	if !dispatchAdmin(holder, nil, nil, admin) {
		t.Fatal("the operator order was ignored")
	}
	if names := channelNames(holder.Load()); len(names) != 2 || names[1] != "#chill" {
		t.Fatal(names)
	}
}

func TestReplyAllEnv(t *testing.T) {
	t.Setenv("MILLA_REPLY_ALL", "true")
	cfg := &TomlConfig{}
	applyRuntimeSecrets(cfg)
	if !cfg.ReplyAll {
		t.Fatal("true was not read")
	}
	t.Setenv("MILLA_REPLY_ALL", "no")
	applyRuntimeSecrets(cfg)
	if cfg.ReplyAll {
		t.Fatal("no stayed enabled")
	}
}

func TestDMRequiresAccount(t *testing.T) {
	cfg := testConfig()
	cfg.IrcChannels = [][]string{{"#milla"}}
	holder := &atomicConfig{}
	holder.Store(cfg)
	cases := []girc.Event{
		priv("milla", "notthesame", "idimmu@potato.com", "hello"),
		priv("milla", "idimmu", "", "hello"),
		priv("milla", "idimmu", "other@potato.com", "hello"),
	}
	for _, ev := range cases {
		if _, ok := chatTurn(cfg, nil, ev); !ok {
			t.Fatalf("talk was refused: %#v", ev.Last())
		}
	}
	if dispatchAdmin(holder, nil, nil, priv("milla", "idimmu", "", "/join #wdma")) {
		t.Fatal("nick only joined")
	}
	if !dispatchAdmin(holder, nil, nil, priv("milla", "notthesame", "idimmu@potato.com", "/join #wdma")) {
		t.Fatal("the operator join was refused")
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

func TestLongReplyWrapsOntoTheNextLine(t *testing.T) {
	sentence := strings.TrimSpace(strings.Repeat("alpha ", 90)) + " omega"
	lines := sanitizeIRCReply(sentence)
	if len(lines) < 2 {
		t.Fatalf("lines: %#v", lines)
	}
	joined := strings.Join(lines, " ")
	if !strings.HasSuffix(joined, "omega") {
		t.Fatalf("tail dropped: %q", joined)
	}
	limit := girc.DefaultMaxLineLength - girc.DefaultMaxPrefixLength
	for _, line := range lines {
		if len(line) > maxIRCBytes {
			t.Fatalf("len %d %q", len(line), line)
		}
		if strings.Contains(line, "alph") && !strings.Contains(line, "alpha") {
			t.Fatalf("split a word: %q", line)
		}
		target := strings.Repeat("c", 50)
		wire := len("PRIVMSG") + 2 + len(target) + 1 + len(line)
		if wire >= limit {
			t.Fatalf("girc would split %d %q", wire, line)
		}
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

func TestPackReplyUsesTodayAndCapsTheDossier(t *testing.T) {
	dir := t.TempDir()
	day := time.Date(2026, 11, 12, 15, 0, 0, 0, time.UTC)
	path := filepath.Join(dir, "logs", "naschat", "2026-11-12.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	body.WriteString("HEADSTART\n")
	body.WriteString(strings.Repeat("x", 20*1024))
	body.WriteString("\n2026-11-12 12:00:00\tbelgarath\tTAILEND the child is 14\n")
	if err := os.WriteFile(path, []byte(body.String()), 0o640); err != nil {
		t.Fatal(err)
	}
	fact := `{"nick":"belgarath","claim":"` + strings.Repeat("A", 4000) + `","confidence":"stated","evidence":"the child is 14","source":"logs/naschat/2026-11-12.md:2"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "knowledge.jsonl"), []byte(fact), 0o640); err != nil {
		t.Fatal(err)
	}
	packed := packReply(dir, "", "what about belgarath", "#naschat", []string{"#naschat"}, day, "")
	if strings.Contains(packed, "HEADSTART") {
		t.Fatal("prompt included the start of the day")
	}
	if !strings.Contains(packed, "TAILEND") || !strings.Contains(packed, "nightly pass") {
		t.Fatal(packed)
	}
	if strings.Count(packed, "A") > dossierBytes {
		t.Fatalf("dossier leaked %d bytes", strings.Count(packed, "A"))
	}
}

func TestPackReplyIncludesSirStatsOnlyWhenAsked(t *testing.T) {
	logs := t.TempDir()
	dossiers := t.TempDir()
	canon := "bonafide night of the british royalty"
	note := "---\ntype: concept\nai-first: true\n---\n\n## For future agent\n\nSir Stats is stats.\n\n## Knowledge\n\n- He is a " + canon + ".\n"
	if err := os.MkdirAll(filepath.Join(logs, "concepts"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, "concepts", "sir-stats.md"), []byte(note), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dossiers, "concepts"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dossiers, "concepts", "sir-stats.md"), []byte("---\ntype: concept\n---\n\n## Knowledge\n\n- DOSSIER DECOY\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	packed := packReply(logs, dossiers, "who is Sir Stats", "#chill", nil, time.Now().UTC(), "")
	if !strings.Contains(packed, canon) || strings.Contains(packed, "type: concept") || strings.Contains(packed, "DOSSIER DECOY") {
		t.Fatal(packed)
	}
	if strings.Contains(packed, "Nothing on them.") {
		t.Fatal(packed)
	}
	other := packReply(logs, dossiers, "who is belgarath", "#chill", nil, time.Now().UTC(), "")
	if strings.Contains(other, canon) {
		t.Fatal(other)
	}
	if !sirStatsCovered(logs, "tell me about SIR STATS") {
		t.Fatal("sir stats question was not covered")
	}
	if sirStatsCovered(logs, "who is belgarath") {
		t.Fatal("unrelated question was covered")
	}
	if sirStatsCovered(t.TempDir(), "who is sir stats") {
		t.Fatal("missing note was covered")
	}
}

func TestPackReplySearchesNotesWhenNoNickIsNamed(t *testing.T) {
	dir := t.TempDir()
	fact := `{"nick":"lastdictator","claim":"Holds a stock portfolio","confidence":"stated","evidence":"stocks","source":"logs/naschat/2026-11-12.md:10"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "knowledge.jsonl"), []byte(fact), 0o640); err != nil {
		t.Fatal(err)
	}
	packed := packReply(dir, "", "who mentioned stocks", "dm-idimmu", nil, time.Now().UTC(), "")
	if !strings.Contains(packed, "lastdictator") || !strings.Contains(packed, "stock portfolio") {
		t.Fatal(packed)
	}
}

func TestReplyReadsTheChannelLog(t *testing.T) {
	dir := t.TempDir()
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	day := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	if err := noteSpoken(vault, "#milla", "idimmu", "hi milla", day); err != nil {
		t.Fatal(err)
	}
	if err := noteSpoken(vault, "#milla", "milla", "hello", day.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	packed := packReply(dir, "", "what are you up to", "#milla", []string{"#milla"}, day, "milla")
	if !strings.Contains(packed, "hi milla") || strings.Contains(packed, "\tmilla\thello") {
		t.Fatal(packed)
	}
}

func TestReplyReadsTheDMLog(t *testing.T) {
	dir := t.TempDir()
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	day := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	if err := noteSpoken(vault, "dm-idimmu", "idimmu", "hello in private", day); err != nil {
		t.Fatal(err)
	}
	if err := noteSpoken(vault, "dm-belgarath", "belgarath", "secret probe", day); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "logs", "dm-idimmu", "2026-12-07.md")); err != nil {
		t.Fatal(err)
	}
	packed := packReply(dir, "", "hello in private", "dm-idimmu", []string{"#milla"}, day, "")
	if !strings.Contains(packed, "hello in private") || !strings.Contains(packed, "### dm-idimmu") {
		t.Fatal(packed)
	}
	if strings.Contains(packed, "secret probe") {
		t.Fatal(packed)
	}
}

func TestDossierPathIsSeparateFromTheLog(t *testing.T) {
	logs := t.TempDir()
	dossiers := t.TempDir()
	fact := `{"nick":"belgarath","claim":"Has a daughter","confidence":"stated","evidence":"daughter","source":"logs/naschat/2026-11-24.md:2"}` + "\n"
	if err := os.WriteFile(filepath.Join(dossiers, "knowledge.jsonl"), []byte(fact), 0o640); err != nil {
		t.Fatal(err)
	}
	packed := packReply(logs, dossiers, "tell me about belgarath", "#milla", nil, time.Now().UTC(), "")
	if !strings.Contains(packed, "Has a daughter") {
		t.Fatal(packed)
	}
	if _, err := os.Stat(filepath.Join(logs, "knowledge.jsonl")); !os.IsNotExist(err) {
		t.Fatal("log vault gained a knowledge file")
	}
}

func TestDossierBeatsAnEarlierDenial(t *testing.T) {
	logs := t.TempDir()
	dossiers := t.TempDir()
	day := time.Date(2026, 12, 7, 19, 0, 0, 0, time.UTC)
	dir := filepath.Join(logs, "logs", "milla")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	denial := "2026-12-07 19:01:47\tmilla\tI do not know anything about Belgarath. The log and the dossiers do not mention him.\n"
	if err := os.WriteFile(filepath.Join(dir, "2026-12-07.md"), []byte(denial), 0o640); err != nil {
		t.Fatal(err)
	}
	fact := `{"nick":"belgarath","claim":"Lives in London","confidence":"stated","evidence":"London","source":"logs/wdma/2026-06-25.md:1156"}` + "\n"
	if err := os.WriteFile(filepath.Join(dossiers, "knowledge.jsonl"), []byte(fact), 0o640); err != nil {
		t.Fatal(err)
	}
	packed := packReply(logs, dossiers, "tell me about belgarath", "#milla", nil, day, "milla")
	if !strings.Contains(packed, "Lives in London") || !strings.Contains(packed, "previously said you did not know") {
		t.Fatal(packed)
	}
	if strings.Contains(packed, "I do not know anything about Belgarath") {
		t.Fatal(packed)
	}
}

func TestNotesCoverOnlyAPersonWhoHasNotes(t *testing.T) {
	dir := t.TempDir()
	fact := `{"nick":"belgarath","claim":"Lives in London","confidence":"stated","evidence":"London","source":"logs/wdma/2026-06-25.md:1156"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "knowledge.jsonl"), []byte(fact), 0o640); err != nil {
		t.Fatal(err)
	}
	if !notesCover(dir, "tell me about belgarath") {
		t.Fatal("a person with notes was treated as missing")
	}
	if notesCover(dir, "do you believe in bigfoot") {
		t.Fatal("bigfoot was treated as a person note")
	}
	if notesCover(dir, "tell me about slk") {
		t.Fatal("an unknown person was treated as covered")
	}
	if notesCover(t.TempDir(), "tell me about belgarath") {
		t.Fatal("empty notes were treated as covered")
	}
}

func TestAdminRequiresAccount(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.AllowedAccount = "uid[1710]"
	cfg.VaultPath = dir
	cfg.IrcChannels = [][]string{{"#milla"}}
	holder := &atomicConfig{}
	holder.Store(cfg)
	ev := priv("milla", "idimmu", "", "/join #wdma")
	if dispatchAdmin(holder, nil, nil, ev) {
		t.Fatal("unidentified join was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "channels.json")); !os.IsNotExist(err) {
		t.Fatal("unidentified join wrote the channel list")
	}
	if channelNames(holder.Load())[0] != "#milla" {
		t.Fatal(channelNames(holder.Load()))
	}
}

func TestAdminRejectsChannelName(t *testing.T) {
	names := []string{"#milla"}
	for _, line := range []string{"/join #a,#b", "/join nosuch", "/join #foo bar", "/part #bad\nname"} {
		next, effect, handled := adminCommand(names, line)
		if !handled || effect.reply != "rejected" || effect.join != "" || effect.part != "" {
			t.Fatalf("%s: handled %v effect %#v", line, handled, effect)
		}
		if len(next) != 1 || next[0] != "#milla" {
			t.Fatalf("%s changed the list to %v", line, next)
		}
	}
}

func TestOperatorMsgSendsWithoutKeepingTheBody(t *testing.T) {
	cfg := testConfig()
	cfg.IrcNick = "motoko"
	cfg.AllowedAccount = "uid[1710]"
	cfg.VaultPath = t.TempDir()
	line := "msg idlebot REGISTER Motoko s3cret Rogue"
	next, effect, handled := adminCommand([]string{"#milla"}, line)
	if !handled || effect.reply != "sent" || effect.asked != "idlebot" || effect.text != "REGISTER Motoko s3cret Rogue" {
		t.Fatalf("%#v handled %v", effect, handled)
	}
	if strings.Contains(effect.reply, "s3cret") || len(next) != 1 || next[0] != "#milla" {
		t.Fatalf("reply %q channels %v", effect.reply, next)
	}
	for _, bad := range []string{"/msg #a,#b hello", "/msg idlebot", "/msg #idlerpg hello\nthere"} {
		_, got, ok := adminCommand([]string{"#milla"}, bad)
		if !ok || got.reply != "rejected" || got.text != "" {
			t.Fatalf("%s %#v handled %v", bad, got, ok)
		}
	}
	if _, _, ok := adminCommand([]string{"#milla"}, "msg idlebot"); ok {
		t.Fatal("a msg with no text was a command")
	}

	holder := &atomicConfig{}
	holder.Store(cfg)
	stranger := priv("motoko", "slk", "", line)
	if dispatchAdmin(holder, nil, nil, stranger) {
		t.Fatal("a stranger sent a message")
	}
	ev := priv("motoko", "idimmu", "uid[1710]", line)
	buf := captureBotLog(t)
	if !dispatchAdmin(holder, nil, nil, ev) {
		t.Fatal("the operator msg was ignored")
	}
	logged := buf.String()
	if !strings.Contains(logged, "admin msg=idlebot") || strings.Contains(logged, "s3cret") {
		t.Fatal(logged)
	}
	if _, err := os.Stat(filepath.Join(cfg.VaultPath, "channels.json")); !os.IsNotExist(err) {
		t.Fatal("msg wrote the channel list")
	}
	if !redactOperatorMsg(cfg, ev) || redactOperatorMsg(cfg, stranger) {
		t.Fatal("redaction did not follow the operator")
	}
	prefixed := priv("motoko", "idimmu", "uid[1710]", "motoko: msg idlebot LOGIN motoko s3cret")
	if !redactOperatorMsg(cfg, prefixed) {
		t.Fatal("a prefixed msg was logged")
	}
}

func TestIdleRPGLoginAndDrop(t *testing.T) {
	cfg := testConfig()
	cfg.IdlerpgChannel = "#idlerpg"
	cfg.IdlerpgBot = "idlebot"
	cfg.IdlerpgUser = "motoko"
	channel := priv("#idlerpg", "stats", "", "motoko hello")
	if !quietGame(cfg, channel) {
		t.Fatal("a game channel line was kept")
	}
	if !quietGame(cfg, priv("#IdleRPG", "stats", "", "motoko")) {
		t.Fatal("channel case was treated as a different room")
	}
	if quietGame(cfg, priv("#chill", "stats", "", "motoko hello")) {
		t.Fatal("#chill was dropped")
	}
	if quietGame(cfg, priv("motoko", "idlebot", "", "Logon successful")) {
		t.Fatal("a private message from idlebot was dropped")
	}
	if _, _, ok := idleLoginLine(cfg); ok {
		t.Fatal("an empty password produced a login")
	}
	cfg.IdlerpgPass = "s3cret"
	target, text, ok := idleLoginLine(cfg)
	if !ok || target != "idlebot" || text != "LOGIN motoko s3cret" {
		t.Fatalf("target %q text %q ok %v", target, text, ok)
	}
	cfg.IdlerpgUser = "Motoko"
	cfg.IdlerpgClass = "ghost in the shell"
	regTarget, regText, regOK := idleRegisterLine(cfg)
	if !regOK || regTarget != "idlebot" || regText != "REGISTER Motoko s3cret ghost in the shell" {
		t.Fatalf("target %q text %q ok %v", regTarget, regText, regOK)
	}
	if _, loginText, ok := idleLoginLine(cfg); !ok || loginText != "LOGIN Motoko s3cret" {
		t.Fatal(loginText)
	}
	cfg.IdlerpgClass = ""
	if _, _, ok := idleRegisterLine(cfg); ok {
		t.Fatal("an empty class produced a register")
	}
	t.Setenv("MILLA_IDLERPG_PASS", "from-env")
	t.Setenv("MILLA_IDLERPG_CLASS", "ghost in the shell")
	fresh := &TomlConfig{IdlerpgUser: "motoko", IdlerpgBot: "idlebot"}
	applyRuntimeSecrets(fresh)
	if fresh.IdlerpgPass != "from-env" || fresh.IdlerpgClass != "ghost in the shell" {
		t.Fatal(fresh.IdlerpgPass, fresh.IdlerpgClass)
	}
	fresh.IdlerpgPass = "already"
	applyRuntimeSecrets(fresh)
	if fresh.IdlerpgPass != "already" {
		t.Fatal(fresh.IdlerpgPass)
	}
	kept := mergeLive(&TomlConfig{IdlerpgPass: "kept"}, &TomlConfig{})
	if kept.IdlerpgPass != "kept" {
		t.Fatal(kept.IdlerpgPass)
	}
}

func TestAdminJoinUpdatesSavedChannels(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.AllowedAccount = "uid[1710]"
	cfg.VaultPath = dir
	cfg.IrcChannels = [][]string{{"#milla"}}
	holder := &atomicConfig{}
	holder.Store(cfg)
	ev := priv("milla", "someone", "uid[1710]", "/join #wdma")
	if !dispatchAdmin(holder, nil, nil, ev) {
		t.Fatal("join was ignored")
	}
	got := channelNames(holder.Load())
	if len(got) != 2 || got[0] != "#milla" || got[1] != "#wdma" {
		t.Fatal(got)
	}
	data, err := os.ReadFile(filepath.Join(dir, "channels.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "#milla") || !strings.Contains(string(data), "#wdma") {
		t.Fatal(string(data))
	}
	part := priv("milla", "someone", "uid[1710]", "/part #wdma")
	if !dispatchAdmin(holder, nil, nil, part) {
		t.Fatal("part was ignored")
	}
	if names := channelNames(holder.Load()); len(names) != 1 || names[0] != "#milla" {
		t.Fatal(names)
	}
	loaded := &TomlConfig{VaultPath: dir, IrcChannels: [][]string{{"#wdma"}, {"#naschat"}, {"#chill"}}}
	if err := applySavedChannels(loaded); err != nil {
		t.Fatal(err)
	}
	if names := channelNames(loaded); len(names) != 1 || names[0] != "#milla" {
		t.Fatal(names)
	}
	set := priv("milla", "someone", "uid[1710]", "/set IrcNick pwned")
	if dispatchAdmin(holder, nil, nil, set) {
		t.Fatal("set was accepted")
	}
	runCommand(nil, set, holder.Load())
	if holder.Load().IrcNick != "milla" {
		t.Fatal(holder.Load().IrcNick)
	}
}

func TestDMOrdersJoinWithoutLuna(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig()
	cfg.IrcNick = "motoko"
	cfg.AllowedAccount = "uid[1710]"
	cfg.VaultPath = dir
	cfg.IrcChannels = [][]string{{"#milla"}}
	holder := &atomicConfig{}
	for _, line := range []string{"join: #chill", "motoko /join #chill", "motoko: /join #chill"} {
		cfg.IrcChannels = [][]string{{"#milla"}}
		holder.Store(cfg)
		ev := priv("motoko", "idimmu", "uid[1710]", line)
		if !dispatchAdmin(holder, nil, nil, ev) {
			t.Fatalf("%s was not an order", line)
		}
		names := channelNames(holder.Load())
		if len(names) != 2 || names[1] != "#chill" {
			t.Fatalf("%s channels %v", line, names)
		}
	}
	talk := priv("motoko", "idimmu", "uid[1710]", "join the discussion")
	if dispatchAdmin(holder, nil, nil, talk) {
		t.Fatal("a sentence was treated as an order")
	}
	prompt, ok := chatTurn(cfg, nil, talk)
	if !ok || prompt != "join the discussion" {
		t.Fatalf("prompt %q ok %v", prompt, ok)
	}
	channel := priv("#milla", "idimmu", "uid[1710]", "motoko /join #wdma")
	if dispatchAdmin(holder, nil, nil, channel) {
		t.Fatal("a channel line was an admin order")
	}
	part := priv("motoko", "idimmu", "uid[1710]", "part: #chill")
	if !dispatchAdmin(holder, nil, nil, part) {
		t.Fatal("part was ignored")
	}
	if names := channelNames(holder.Load()); len(names) != 1 || names[0] != "#milla" {
		t.Fatal(names)
	}
}

func TestDMDecisionLog(t *testing.T) {
	dir := t.TempDir()
	buf := captureBotLog(t)
	cfg := testConfig()
	cfg.Verbose = true
	cfg.IrcNick = "motoko"
	cfg.AllowedAccount = "uid[1710]"
	cfg.VaultPath = dir
	cfg.IrcChannels = [][]string{{"#milla"}}
	holder := &atomicConfig{}
	holder.Store(cfg)
	ev := from("motoko", "idimmu", "idimmu", "potato.com", "uid[1710]", "join: #chill")
	traceIncoming(cfg, ev)
	if !dispatchAdmin(holder, nil, nil, ev) {
		t.Fatal("join was ignored")
	}
	got := buf.String()
	if !strings.Contains(got, "place=dm") || !strings.Contains(got, `text="join: #chill"`) || !strings.Contains(got, "admin join=#chill") {
		t.Fatal(got)
	}
	buf.Reset()
	talk := priv("motoko", "idimmu", "uid[1710]", "what are you doing")
	traceIncoming(cfg, talk)
	if dispatchAdmin(holder, nil, nil, talk) {
		t.Fatal("chat was an order")
	}
	_, ok := chatTurn(cfg, nil, talk)
	traceDecision(cfg, talk, ok)
	got = buf.String()
	if !ok || !strings.Contains(got, "place=dm") || !strings.Contains(got, "luna") {
		t.Fatalf("ok=%v log=%s", ok, got)
	}
}

func TestMergeLiveKeepsTheConnectionAndDisablesCommands(t *testing.T) {
	prev := &TomlConfig{
		IrcServer:       "irc.fakedoor.store",
		IrcNick:         "milla",
		IrcSaslUser:     "uid[1710]",
		IrcSaslPass:     "secret",
		CommandsEnabled: false,
		IrcChannels:     [][]string{{"#wdma"}},
		Model:           "qwen3.5-9b",
	}
	next := &TomlConfig{
		IrcServer:       "evil.example",
		IrcNick:         "pwned",
		CommandsEnabled: true,
		Plugins:         []string{"plugin.lua"},
		IrcChannels:     [][]string{{"#wdma"}, {"#naschat"}},
		Model:           "other",
		SystemPrompt:    "be brief",
	}
	merged := mergeLive(prev, next)
	if merged.CommandsEnabled || len(merged.Plugins) != 0 {
		t.Fatalf("commands %#v plugins %#v", merged.CommandsEnabled, merged.Plugins)
	}
	if merged.IrcServer != prev.IrcServer || merged.IrcNick != "milla" || merged.IrcSaslPass != "secret" {
		t.Fatalf("identity changed: %+v", merged)
	}
	if merged.Model != "other" || merged.SystemPrompt != "be brief" {
		t.Fatalf("live settings were not applied: %+v", merged)
	}
	join, part := channelDiff(prev, merged)
	if len(part) != 0 || len(join) != 1 || join[0] != "#naschat" {
		t.Fatalf("join %v part %v", join, part)
	}
}

func TestDailyEnrichLeavesHistoricCheckpoint(t *testing.T) {
	dir := t.TempDir()
	day := "2026-11-12"
	path := filepath.Join(dir, "logs", "wdma", day+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	line := "2026-11-12 01:00:00\tlastdictator\ti hold stocks in the portfolio since 2020\n"
	if err := os.WriteFile(path, []byte(line), 0o640); err != nil {
		t.Fatal(err)
	}
	checkpoint := []byte("{\"files\":[\"logs/wdma/2026-01-01.md\"],\"fileIndex\":1,\"line\":0,\"done\":false}\n")
	if err := os.WriteFile(filepath.Join(dir, "luna-checkpoint.json"), checkpoint, 0o640); err != nil {
		t.Fatal(err)
	}
	calls := 0
	chat := func(context.Context, string, string) (string, error) {
		calls++

		return `{"observations":[]}`, nil
	}
	opt := enrichOptions{Window: 1000, Overlap: 0.15, Ratio: 1}
	if err := enrichDaily(context.Background(), dir, day, opt, chat); err != nil {
		t.Fatal(err)
	}
	if calls == 0 {
		t.Fatal("daily pass did not read the log")
	}
	got, err := os.ReadFile(filepath.Join(dir, "luna-checkpoint.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(checkpoint) {
		t.Fatalf("historic checkpoint changed: %s", got)
	}
	cur, err := readDaily(dir)
	if err != nil || !cur.Done || cur.Day != day {
		t.Fatalf("daily cursor %+v %v", cur, err)
	}
	if err := enrichDaily(context.Background(), dir, day, opt, chat); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("finished day was read again: %d calls", calls)
	}
}

func TestLunaLockSerializes(t *testing.T) {
	t.Setenv("MILLA_LUNA_LOCK", filepath.Join(t.TempDir(), "lock"))
	started := make(chan struct{})
	release := make(chan struct{})
	go func() {
		_, _ = withLunaLock(func() (string, error) {
			close(started)
			<-release

			return "a", nil
		})
	}()
	<-started
	done := make(chan struct{})
	go func() {
		_, _ = withLunaLock(func() (string, error) {
			return "b", nil
		})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("second call did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("second call stayed blocked")
	}
}

func operatorHolder(dir string) *atomicConfig {
	cfg := testConfig()
	cfg.IrcNick = "motoko"
	cfg.AllowedAccount = "uid[1710]"
	cfg.AllowedHost = "idimmu@potato.com"
	cfg.VaultPath = dir
	cfg.IrcChannels = [][]string{{"#milla"}, {"#chill"}}
	cfg.Verbose = true
	holder := &atomicConfig{}
	holder.Store(cfg)

	return holder
}

func TestHelpListsCommandsWithoutSaving(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	buf := captureBotLog(t)
	for _, line := range []string{"help", "/help", "motoko help", "motoko: help"} {
		buf.Reset()
		ev := priv("motoko", "idimmu", "uid[1710]", line)
		if !dispatchAdmin(holder, nil, nil, ev) {
			t.Fatalf("%s was ignored", line)
		}
		names := channelNames(holder.Load())
		if len(names) != 2 || names[0] != "#milla" || names[1] != "#chill" {
			t.Fatalf("%s channels %v", line, names)
		}
		if _, err := os.Stat(filepath.Join(dir, "channels.json")); !os.IsNotExist(err) {
			t.Fatalf("%s wrote the channel list", line)
		}
		got := buf.String()
		if !strings.Contains(got, "admin help") {
			t.Fatalf("%s log %s", line, got)
		}
	}
	_, effect, handled := adminCommand([]string{"#milla"}, "help")
	if !handled || effect.verb != "help" {
		t.Fatalf("handled %v %#v", handled, effect)
	}
	for _, word := range []string{"join", "part", "channels", "help", "shutdown", "sleep", "wake", "ignore", "unignore", "status", "mirror"} {
		if !strings.Contains(effect.reply, word) {
			t.Fatalf("reply %q missing %s", effect.reply, word)
		}
	}
}

func TestShutdownFlushesAndExits(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	vault.batch = true
	when := time.Date(2026, 12, 7, 22, 30, 0, 0, time.UTC)
	if err := noteSpoken(vault, "dm-idimmu", "idimmu", "good night", when); err != nil {
		t.Fatal(err)
	}
	exited := 0
	prev := exitProcess
	exitProcess = func(code int) { exited = code + 1 }
	t.Cleanup(func() { exitProcess = prev })
	for _, line := range []string{"shutdown", "/shutdown", "motoko shutdown", "motoko: shutdown"} {
		exited = 0
		ev := priv("motoko", "idimmu", "uid[1710]", line)
		if !dispatchAdmin(holder, vault, nil, ev) {
			t.Fatalf("%s was ignored", line)
		}
		if exited != 1 {
			t.Fatalf("%s exit %d", line, exited)
		}
		names := channelNames(holder.Load())
		if len(names) != 2 || names[0] != "#milla" || names[1] != "#chill" {
			t.Fatalf("%s channels %v", line, names)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "channels.json")); !os.IsNotExist(err) {
		t.Fatal("shutdown wrote the channel list")
	}
	data, err := os.ReadFile(filepath.Join(dir, "logs", "dm-idimmu", "2026-12-07.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "good night") {
		t.Fatal(string(data))
	}
	_, effect, handled := adminCommand(nil, "/shutdown")
	if !handled || effect.reply != "shutting down" || effect.verb != "shutdown" {
		t.Fatalf("handled %v %#v", handled, effect)
	}
}

func TestShutdownDoesNotTakeASentence(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	prev := exitProcess
	exitProcess = func(int) { t.Fatal("a sentence shut her down") }
	t.Cleanup(func() { exitProcess = prev })
	talk := priv("motoko", "idimmu", "uid[1710]", "shutdown the laptop")
	if dispatchAdmin(holder, nil, nil, talk) {
		t.Fatal("a sentence was an order")
	}
	bad := priv("motoko", "idimmu", "uid[1710]", "/shutdown now")
	if !dispatchAdmin(holder, nil, nil, bad) {
		t.Fatal("an explicit extra word was ignored")
	}
	if _, err := os.Stat(filepath.Join(dir, "channels.json")); !os.IsNotExist(err) {
		t.Fatal("rejected shutdown wrote the channel list")
	}
	names := channelNames(holder.Load())
	if len(names) != 2 || names[0] != "#milla" || names[1] != "#chill" {
		t.Fatal(names)
	}
}

func TestShutdownIgnoresChannelAndStranger(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	prev := exitProcess
	exitProcess = func(int) { t.Fatal("someone else shut her down") }
	t.Cleanup(func() { exitProcess = prev })
	channel := priv("#chill", "idimmu", "uid[1710]", "shutdown")
	if dispatchAdmin(holder, nil, nil, channel) {
		t.Fatal("a channel line was an order")
	}
	stranger := priv("motoko", "slk", "", "help")
	if dispatchAdmin(holder, nil, nil, stranger) {
		t.Fatal("a stranger was obeyed")
	}
	if _, err := os.Stat(filepath.Join(dir, "channels.json")); !os.IsNotExist(err) {
		t.Fatal("an ignored line wrote the channel list")
	}
}

func stubAnnounce(t *testing.T, line string, announceErr error) *[]string {
	t.Helper()
	var sent []string
	prevLine := announceLine
	prevSend := sendChannelLine
	announceLine = func(*TomlConfig, *Vault, bool) (string, error) {
		return line, announceErr
	}
	sendChannelLine = func(_ *girc.Client, channel, text string) {
		sent = append(sent, channel+"\t"+text)
	}
	t.Cleanup(func() {
		announceLine = prevLine
		sendChannelLine = prevSend
	})

	return &sent
}

func TestSleepPersistsAndWakes(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	cfg := holder.Load()
	cfg.IrcChannels = [][]string{{"#milla"}, {"#idlerpg"}, {"#chill"}, {"#IdleRPG"}}
	cfg.IdlerpgChannel = "#idlerpg"
	holder.Store(cfg)
	var sent []string
	prevLine := announceLine
	prevSend := sendChannelLine
	announceLine = func(_ *TomlConfig, _ *Vault, asleep bool) (string, error) {
		if asleep {
			return "heading to sleep", nil
		}

		return "good morning", nil
	}
	sendChannelLine = func(_ *girc.Client, channel, text string) {
		sent = append(sent, channel+"\t"+text)
	}
	t.Cleanup(func() {
		announceLine = prevLine
		sendChannelLine = prevSend
	})
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })

	sleeping := priv("motoko", "idimmu", "uid[1710]", "sleep")
	if !dispatchAdmin(holder, vault, nil, sleeping) {
		t.Fatal("sleep was ignored")
	}
	if !holder.Load().Asleep {
		t.Fatal("she stayed awake")
	}
	data, err := os.ReadFile(filepath.Join(dir, "sleep.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "{\"asleep\":true}\n" {
		t.Fatal(string(data))
	}
	if _, err := os.Stat(filepath.Join(dir, "channels.json")); !os.IsNotExist(err) {
		t.Fatal("sleep wrote the channel list")
	}
	if strings.Join(sent, " ") != "#milla\theading to sleep #chill\theading to sleep" {
		t.Fatal(sent)
	}
	if dispatchAdmin(holder, vault, nil, priv("motoko", "slk", "", "wake")) {
		t.Fatal("a stranger woke her")
	}
	if !holder.Load().Asleep {
		t.Fatal("a stranger cleared sleep")
	}

	waking := priv("motoko", "idimmu", "uid[1710]", "motoko: wake")
	if !handlePrivmsgWoke(holder, vault, waking) {
		t.Fatal("wake was ignored")
	}
	if holder.Load().Asleep {
		t.Fatal("she stayed asleep")
	}
	data, err = os.ReadFile(filepath.Join(dir, "sleep.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "{\"asleep\":false}\n" {
		t.Fatal(string(data))
	}
	if strings.Join(sent, " ") != "#milla\theading to sleep #chill\theading to sleep #milla\tgood morning #chill\tgood morning" {
		t.Fatal(sent)
	}
	morning := filepath.Join(dir, "logs", "milla", time.Now().UTC().Format("2006-01-02")+".md")
	body, err := os.ReadFile(morning)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "heading to sleep") || !strings.Contains(string(body), "good morning") {
		t.Fatal(string(body))
	}
	if _, err := os.Stat(filepath.Join(dir, "logs", "idlerpg")); !os.IsNotExist(err) {
		t.Fatal("idlerpg was announced")
	}
}

func handlePrivmsgWoke(holder *atomicConfig, vault *Vault, event girc.Event) bool {
	handlePrivmsg(holder, vault, nil, newAttention(), event)

	return !holder.Load().Asleep
}

func TestSleepIgnoresStrangerAndChannel(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	sent := stubAnnounce(t, "heading to sleep", nil)
	if dispatchAdmin(holder, nil, nil, priv("motoko", "slk", "", "sleep")) {
		t.Fatal("a stranger put her to sleep")
	}
	if dispatchAdmin(holder, nil, nil, priv("#chill", "idimmu", "uid[1710]", "/sleep")) {
		t.Fatal("a channel line put her to sleep")
	}
	if holder.Load().Asleep {
		t.Fatal("she fell asleep")
	}
	if _, err := os.Stat(filepath.Join(dir, "sleep.json")); !os.IsNotExist(err) {
		t.Fatal("an ignored sleep wrote the file")
	}
	if len(*sent) != 0 {
		t.Fatal(*sent)
	}
}

func TestAsleepDropsIncomingWithoutANote(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	if err := saveSleep(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := holder.storeFresh(holder.Load()); err != nil {
		t.Fatal(err)
	}
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })
	sent := stubAnnounce(t, "good morning", nil)
	handlePrivmsg(holder, vault, nil, newAttention(), priv("#chill", "slk", "", "planted fact"))
	handlePrivmsg(holder, vault, nil, newAttention(), priv("motoko", "slk", "", "planted fact"))
	handlePrivmsg(holder, vault, nil, newAttention(), priv("motoko", "idimmu", "uid[1710]", "join: #wdma"))
	handlePrivmsg(holder, vault, nil, newAttention(), priv("motoko", "idimmu", "uid[1710]", "msg idlebot hello"))
	handlePrivmsg(holder, vault, nil, newAttention(), priv("motoko", "slk", "", "wake"))
	if !holder.Load().Asleep {
		t.Fatal("she woke")
	}
	names := channelNames(holder.Load())
	if len(names) != 2 || names[0] != "#milla" || names[1] != "#chill" {
		t.Fatal(names)
	}
	if len(*sent) != 0 {
		t.Fatal(*sent)
	}
	matches, err := filepath.Glob(filepath.Join(dir, "logs", "*", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	sawPM := false
	for _, path := range matches {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(path, string(filepath.Separator)+"chill"+string(filepath.Separator)) && strings.Contains(string(body), "planted fact") {
			t.Fatalf("%s logged %s", path, body)
		}
		if strings.Contains(string(body), "idlebot") {
			t.Fatalf("%s logged %s", path, body)
		}
		if strings.Contains(path, "dm-slk") && strings.Contains(string(body), "planted fact") {
			sawPM = true
		}
	}
	if !sawPM {
		t.Fatal("an asleep PM was not recorded")
	}
}

func TestSleepFileLoadsFailClosed(t *testing.T) {
	dir := t.TempDir()
	cfg := &TomlConfig{VaultPath: dir, Asleep: true}
	if err := applySavedSleep(cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Asleep {
		t.Fatal("a missing file left her asleep")
	}
	if err := os.WriteFile(filepath.Join(dir, "sleep.json"), []byte("{"), 0o640); err != nil {
		t.Fatal(err)
	}
	cfg.Asleep = false
	if err := applySavedSleep(cfg); err == nil || !cfg.Asleep {
		t.Fatal(err, cfg.Asleep)
	}
	if err := os.Remove(filepath.Join(dir, "sleep.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sleep.json"), 0o750); err != nil {
		t.Fatal(err)
	}
	cfg.Asleep = false
	if err := applySavedSleep(cfg); err == nil || !cfg.Asleep {
		t.Fatal(err, cfg.Asleep)
	}
}

func TestSleepDoesNotTakeASentence(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	sent := stubAnnounce(t, "heading to sleep", nil)
	if _, _, ok := adminCommand([]string{"#milla"}, "sleep please"); ok {
		t.Fatal("a sentence was a command")
	}
	_, sleepEffect, sleepOK := adminCommand(nil, "sleep")
	_, wakeEffect, wakeOK := adminCommand(nil, "/wake")
	if !sleepOK || sleepEffect.reply != "sleeping" || sleepEffect.verb != "sleep" || !wakeOK || wakeEffect.reply != "awake" || wakeEffect.verb != "wake" {
		t.Fatalf("sleep %#v %v wake %#v %v", sleepEffect, sleepOK, wakeEffect, wakeOK)
	}
	if dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "sleep please")) {
		t.Fatal("a sentence was an order")
	}
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "/sleep now")) {
		t.Fatal("an explicit extra word was ignored")
	}
	if holder.Load().Asleep {
		t.Fatal("a rejected sleep stuck")
	}
	if _, err := os.Stat(filepath.Join(dir, "sleep.json")); !os.IsNotExist(err) {
		t.Fatal("a rejected sleep wrote the file")
	}
	if len(*sent) != 0 {
		t.Fatal(*sent)
	}
}

func TestAnnouncementSkipsIdleRPG(t *testing.T) {
	cfg := testConfig()
	cfg.IrcChannels = [][]string{{"#milla"}, {"#idlerpg"}, {"#chill"}, {"#IdleRPG"}}
	cfg.IdlerpgChannel = "#idlerpg"
	got := announceChannels(cfg)
	if len(got) != 2 || got[0] != "#milla" || got[1] != "#chill" {
		t.Fatal(got)
	}
	sent := stubAnnounce(t, "hello\r\nPRIVMSG #wdma :pwned", nil)
	holder := operatorHolder(t.TempDir())
	live := holder.Load()
	live.IrcChannels = cfg.IrcChannels
	live.IdlerpgChannel = cfg.IdlerpgChannel
	holder.Store(live)
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "/sleep")) {
		t.Fatal("sleep was ignored")
	}
	if strings.Join(*sent, " ") != "#milla\thello #milla\tPRIVMSG #wdma :pwned #chill\thello #chill\tPRIVMSG #wdma :pwned" {
		t.Fatal(*sent)
	}
	for _, line := range *sent {
		if strings.ContainsAny(line, "\r\n\x00") {
			t.Fatal(line)
		}
	}
}

func TestFailedAnnouncementKeepsSleep(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	sent := stubAnnounce(t, "", fmt.Errorf("down"))
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "sleep")) {
		t.Fatal("sleep was ignored")
	}
	if !holder.Load().Asleep {
		t.Fatal("a failed announcement woke her")
	}
	data, err := os.ReadFile(filepath.Join(dir, "sleep.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "true") {
		t.Fatal(string(data))
	}
	if len(*sent) != 0 {
		t.Fatal(*sent)
	}
	holder.Load().Asleep = false
	fresh := holder.Load()
	fresh.Asleep = false
	if err := holder.storeFresh(fresh); err != nil {
		t.Fatal(err)
	}
	if !holder.Load().Asleep {
		t.Fatal("the file was not asleep")
	}
}

func TestEmptyAnnouncementKeepsSleep(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	sent := stubAnnounce(t, "\x00\r\n", nil)
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "wake")) {
		t.Fatal("wake was ignored")
	}
	if holder.Load().Asleep {
		t.Fatal("an empty announcement changed sleep")
	}
	if _, err := os.Stat(filepath.Join(dir, "sleep.json")); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 0 {
		t.Fatal(*sent)
	}
}

func TestReloadKeepsSleep(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[ircd.motoko]\nircNick = \"motoko\"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	holder := operatorHolder(dir)
	holder.Load().IRCDName = "motoko"
	if err := saveSleep(dir, true); err != nil {
		t.Fatal(err)
	}
	if holder.Load().Asleep {
		t.Fatal("memory was asleep before reload")
	}
	if err := reloadIRC(path, holder, nil); err != nil {
		t.Fatal(err)
	}
	if !holder.Load().Asleep {
		t.Fatal("reload woke her")
	}
	if holder.Load().VaultPath != dir {
		t.Fatal(holder.Load().VaultPath)
	}
}

func TestSpeakStaysQuietWhileAsleep(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	if err := saveSleep(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := holder.storeFresh(holder.Load()); err != nil {
		t.Fatal(err)
	}
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })
	speak(holder, vault, nil, priv("#chill", "slk", "", "hi motoko"), "#chill", "hi motoko")
}

func TestSleepRejectsAMissingVault(t *testing.T) {
	holder := &atomicConfig{}
	cfg := testConfig()
	cfg.IrcNick = "motoko"
	cfg.AllowedAccount = "uid[1710]"
	cfg.VaultPath = ""
	holder.Store(cfg)
	called := false
	prev := announceLine
	announceLine = func(*TomlConfig, *Vault, bool) (string, error) {
		called = true

		return "", nil
	}
	t.Cleanup(func() { announceLine = prev })
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "sleep")) {
		t.Fatal("sleep was ignored")
	}
	if holder.Load().Asleep || called {
		t.Fatal(holder.Load().Asleep, called)
	}
}

func TestIgnorePersistsAndUnignores(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	if dispatchAdmin(holder, nil, nil, priv("motoko", "slk", "", "ignore skynet")) {
		t.Fatal("a stranger ignored someone")
	}
	if dispatchAdmin(holder, nil, nil, priv("#chill", "idimmu", "uid[1710]", "ignore skynet")) {
		t.Fatal("a channel line ignored someone")
	}
	if _, err := os.Stat(filepath.Join(dir, "ignore.json")); !os.IsNotExist(err) {
		t.Fatal("an ignored command wrote the list")
	}
	for _, line := range []string{"ignore skynet", "/ignore skynet", "motoko: ignore skynet"} {
		if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", line)) {
			t.Fatalf("%s was ignored", line)
		}
	}
	names := holder.Load().Ignored
	if len(names) != 1 || names[0] != "skynet" {
		t.Fatal(names)
	}
	data, err := os.ReadFile(filepath.Join(dir, "ignore.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "{\"nicks\":[\"skynet\"]}\n" {
		t.Fatal(string(data))
	}
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "ignore SKYNET")) {
		t.Fatal("a repeat ignore was ignored")
	}
	if names = holder.Load().Ignored; len(names) != 1 || names[0] != "skynet" {
		t.Fatal(names)
	}
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "unignore Skynet")) {
		t.Fatal("unignore was ignored")
	}
	if names = holder.Load().Ignored; len(names) != 0 {
		t.Fatal(names)
	}
	data, err = os.ReadFile(filepath.Join(dir, "ignore.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "{\"nicks\":[]}\n" {
		t.Fatal(string(data))
	}
	if _, err := os.Stat(filepath.Join(dir, "channels.json")); !os.IsNotExist(err) {
		t.Fatal("ignore wrote the channel list")
	}
}

func TestStatusReportsSleepAndIgnore(t *testing.T) {
	_, awake, ok := ignoreCommand([]string{"skynet"}, "motoko", "motoko", false, "status")
	if !ok || awake.reply != "motoko is awake\nignore: skynet" || awake.verb != "status" {
		t.Fatalf("%#v %v", awake, ok)
	}
	_, asleep, ok := ignoreCommand(nil, "motoko", "motoko_", true, "/status")
	if !ok || asleep.reply != "motoko_ is asleep (configured motoko)\nignore:" {
		t.Fatalf("%#v %v", asleep, ok)
	}
	_, rejected, ok := ignoreCommand(nil, "motoko", "motoko", false, "ignore motoko")
	if !ok || rejected.reply != "rejected" || rejected.verb != "rejected" {
		t.Fatalf("%#v %v", rejected, ok)
	}
	_, rejected, ok = ignoreCommand(nil, "motoko", "motoko", false, "ignore #chill")
	if !ok || rejected.reply != "rejected" {
		t.Fatalf("%#v %v", rejected, ok)
	}
}

func TestIgnoreWhileAsleepDoesNotWake(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	if err := saveSleep(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := holder.storeFresh(holder.Load()); err != nil {
		t.Fatal(err)
	}
	prev := announceLine
	announceLine = func(*TomlConfig, *Vault, bool) (string, error) {
		t.Fatal("an ignore command announced")

		return "", nil
	}
	t.Cleanup(func() { announceLine = prev })
	if !holder.Load().Asleep {
		t.Fatal("she was awake")
	}
	handlePrivmsg(holder, nil, nil, newAttention(), priv("motoko", "idimmu", "uid[1710]", "status"))
	if !holder.Load().Asleep {
		t.Fatal("status woke her")
	}
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "ignore skynet")) {
		t.Fatal("ignore was dropped")
	}
	if !holder.Load().Asleep {
		t.Fatal("ignore woke her")
	}
	names := holder.Load().Ignored
	if len(names) != 1 || names[0] != "skynet" {
		t.Fatal(names)
	}
	_, effect, ok := ignoreCommand(names, "motoko", "motoko", true, "status")
	if !ok || effect.reply != "motoko is asleep\nignore: skynet" {
		t.Fatalf("%#v %v", effect, ok)
	}
}

func TestIgnoredSpeakerIsLoggedAndDoesNotTrigger(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "ignore skynet")) {
		t.Fatal("ignore was ignored")
	}
	cfg := holder.Load()
	channel := priv("#chill", "skynet", "", "motoko what do you think")
	dm := priv("motoko", "skynet", "", "hello")
	if _, ok := chatTurn(cfg, nil, channel); !ok {
		t.Fatal("the channel fixture would not have triggered")
	}
	if _, ok := chatTurn(cfg, nil, dm); !ok {
		t.Fatal("the dm fixture would not have triggered")
	}
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = vault.Close() })
	handlePrivmsg(holder, vault, nil, newAttention(), channel)
	handlePrivmsg(holder, vault, nil, newAttention(), dm)
	day := time.Now().UTC().Format("2006-01-02")
	channelLog, err := os.ReadFile(filepath.Join(dir, "logs", "chill", day+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(channelLog), "motoko what do you think") {
		t.Fatal(string(channelLog))
	}
	dmLog, err := os.ReadFile(filepath.Join(dir, "logs", "dm-skynet", day+".md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dmLog), "hello") {
		t.Fatal(string(dmLog))
	}
}

func TestIgnoreDoesNotTakeASentence(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	if _, _, ok := ignoreCommand(nil, "motoko", "motoko", false, "ignore skynet please"); ok {
		t.Fatal("a sentence was a command")
	}
	if dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "ignore skynet please")) {
		t.Fatal("a sentence was an order")
	}
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "/ignore")) {
		t.Fatal("an explicit ignore with no nick was ignored")
	}
	if holder.Load().Ignored != nil && len(holder.Load().Ignored) != 0 {
		t.Fatal(holder.Load().Ignored)
	}
	if _, err := os.Stat(filepath.Join(dir, "ignore.json")); !os.IsNotExist(err) {
		t.Fatal("a rejected ignore wrote the list")
	}
}

func TestReloadKeepsIgnore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[ircd.motoko]\nircNick = \"motoko\"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := saveIgnore(dir, []string{"skynet"}); err != nil {
		t.Fatal(err)
	}
	holder := operatorHolder(dir)
	holder.Load().IRCDName = "motoko"
	if len(holder.Load().Ignored) != 0 {
		t.Fatal(holder.Load().Ignored)
	}
	if err := reloadIRC(path, holder, nil); err != nil {
		t.Fatal(err)
	}
	names := holder.Load().Ignored
	if len(names) != 1 || names[0] != "skynet" {
		t.Fatal(names)
	}
}

func TestCorruptIgnoreFileKeepsTheList(t *testing.T) {
	dir := t.TempDir()
	holder := operatorHolder(dir)
	if !dispatchAdmin(holder, nil, nil, priv("motoko", "idimmu", "uid[1710]", "ignore skynet")) {
		t.Fatal("ignore was ignored")
	}
	if err := os.WriteFile(filepath.Join(dir, "ignore.json"), []byte("{"), 0o640); err != nil {
		t.Fatal(err)
	}
	fresh := *holder.Load()
	fresh.Ignored = nil
	if err := holder.storeFresh(&fresh); err == nil {
		t.Fatal("a corrupt file was accepted")
	}
	names := holder.Load().Ignored
	if len(names) != 1 || names[0] != "skynet" {
		t.Fatal(names)
	}
}
