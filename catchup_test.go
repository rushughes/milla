package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCatchupAppendsTailAndKeepsKnowledge(t *testing.T) {
	dir := t.TempDir()
	vault, err := OpenVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw1 := "2026-11-24 01:00:00\tBelgarath\talready here"
	line, err := parseWeechatLine(raw1)
	if err != nil {
		t.Fatal(err)
	}
	if err := vault.record("#wdma", line); err != nil {
		t.Fatal(err)
	}
	if err := vault.Close(); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(dir, "people", "belgarath.md")
	body, err := os.ReadFile(note)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(body), "Nothing durable yet.\n", "- Has a daughter.\n", 1)
	if updated == string(body) {
		t.Fatal("knowledge placeholder missing")
	}
	if err := os.WriteFile(note, []byte(updated), 0o640); err != nil {
		t.Fatal(err)
	}
	checkpoint := []byte("{\"files\":[\"logs/wdma/2026-11-24.md\"],\"fileIndex\":1,\"line\":0,\"done\":true}\n")
	if err := os.WriteFile(filepath.Join(dir, "luna-checkpoint.json"), checkpoint, 0o640); err != nil {
		t.Fatal(err)
	}
	knowledge := []byte("{\"nick\":\"belgarath\",\"claim\":\"Has a daughter.\",\"confidence\":\"stated\",\"evidence\":\"daughter\",\"source\":\"logs/wdma/2026-11-24.md:1\"}\n")
	if err := os.WriteFile(filepath.Join(dir, "knowledge.jsonl"), knowledge, 0o640); err != nil {
		t.Fatal(err)
	}
	raw2 := "2026-11-24 02:00:00\tBelgarath\tnew line about home"
	raw3 := "2026-11-25 03:00:00\tBelgarath\tthe next day at home"
	raw4 := "2026-12-11 04:00:00\tBelgarath\ttoday stays out"
	logPath := filepath.Join(dir, "irc.wdma.#wdma.weechatlog")
	if err := os.WriteFile(logPath, []byte(raw1+"\n"+raw2+"\n"+raw3+"\n"+raw4+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	until := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	result, err := catchupWeechat(dir, []string{logPath}, until)
	if err != nil {
		t.Fatal(err)
	}
	if result.Appended != 2 || result.Created != 1 || len(result.Mismatches) != 0 {
		t.Fatalf("result %+v", result)
	}
	day, err := os.ReadFile(filepath.Join(dir, "logs", "wdma", "2026-11-24.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(day) != raw1+"\n"+raw2+"\n" {
		t.Fatalf("day rewritten: %q", day)
	}
	if _, err := os.Stat(filepath.Join(dir, "logs", "wdma", "2026-12-11.md")); !os.IsNotExist(err) {
		t.Fatal("open day was written")
	}
	noteBody, err := os.ReadFile(note)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(noteBody), "- Has a daughter.") || !strings.Contains(string(noteBody), "message_count: 3") {
		t.Fatalf("note %s", noteBody)
	}
	gotCheckpoint, err := os.ReadFile(filepath.Join(dir, "luna-checkpoint.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotCheckpoint) != string(checkpoint) {
		t.Fatalf("checkpoint changed: %s", gotCheckpoint)
	}
	gotKnowledge, err := os.ReadFile(filepath.Join(dir, "knowledge.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotKnowledge) != string(knowledge) {
		t.Fatalf("knowledge changed: %s", gotKnowledge)
	}
	again, err := catchupWeechat(dir, []string{logPath}, until)
	if err != nil {
		t.Fatal(err)
	}
	if again.Appended != 0 {
		t.Fatalf("second catchup appended %d", again.Appended)
	}
	noteAgain, err := os.ReadFile(note)
	if err != nil {
		t.Fatal(err)
	}
	if string(noteAgain) != string(noteBody) {
		t.Fatal("second catchup rewrote the person note")
	}
}

func TestCatchupMismatchLeavesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "wdma", "2026-11-24.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	original := "2026-11-24 01:00:00\tBelgarath\toriginal line\n"
	if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "irc.wdma.#wdma.weechatlog")
	if err := os.WriteFile(logPath, []byte("2026-11-24 01:00:00\tBelgarath\tdifferent line\n2026-11-24 02:00:00\tBelgarath\tlater\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	result, err := catchupWeechat(dir, []string{logPath}, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Mismatches) != 1 || result.Appended != 0 {
		t.Fatalf("result %+v", result)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Fatalf("mismatched file changed: %q", got)
	}
}

func TestSinceEnrichesTheTailWithoutTouchingTheCheckpoint(t *testing.T) {
	dir := t.TempDir()
	rel := "logs/wdma/2026-11-25.md"
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	body := "2026-11-25 01:00:00\tBelgarath\talready enriched\n2026-11-25 02:00:00\tBelgarath\tI live in Spain with the kids\n"
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	marks := map[string]catchupFile{
		rel: {Path: rel, Before: 1, After: 2, Census: 2},
	}
	if err := writeCatchupMarks(dir, marks); err != nil {
		t.Fatal(err)
	}
	checkpoint := []byte("{\"files\":[\"logs/wdma/2026-11-24.md\"],\"fileIndex\":1,\"line\":0,\"done\":true}\n")
	if err := os.WriteFile(filepath.Join(dir, "luna-checkpoint.json"), checkpoint, 0o640); err != nil {
		t.Fatal(err)
	}
	calls := 0
	chat := func(context.Context, string, string) (string, error) {
		calls++

		return `{"observations":[{"nick":"Belgarath","claim":"Belgarath lives in Spain.","confidence":"stated","evidence":"I live in Spain","source":"logs/wdma/2026-11-25.md:2"}]}`, nil
	}
	opt := enrichOptions{Window: 1000, Overlap: 0.15, Ratio: 1}
	if err := enrichSince(context.Background(), dir, "2026-11-25", opt, chat); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls %d", calls)
	}
	knowledge, err := os.ReadFile(filepath.Join(dir, "knowledge.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(knowledge), "lives in Spain") {
		t.Fatalf("knowledge %s", knowledge)
	}
	got, err := os.ReadFile(filepath.Join(dir, "luna-checkpoint.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(checkpoint) {
		t.Fatalf("checkpoint changed: %s", got)
	}
	if err := enrichSince(context.Background(), dir, "2026-11-25", opt, chat); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("finished tail was read again: %d", calls)
	}
	again, err := os.ReadFile(filepath.Join(dir, "knowledge.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(knowledge) {
		t.Fatalf("duplicate facts: %s", again)
	}
}

func TestEntitiesKeepSpainVisitAndSirStats(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "concepts"), 0o750); err != nil {
		t.Fatal(err)
	}
	note := "---\ntype: concept\n---\n\n## Knowledge\n\n- He is a knight.\n\n## Episodes\n\nEPISODE ONE\n\n## Inferences\n\nNone yet.\n"
	if err := os.WriteFile(filepath.Join(dir, "concepts", "sir-stats.md"), []byte(note), 0o640); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		"2026-10-31 12:00:00\tidimmu\tthe kids where i live in spain are having a party",
		"2026-07-28 12:00:00\tjwnin|hols\twe are considering a weekend in London in September",
		"2026-07-28 12:01:00\tjwnin|hols\ti might reset my ignore list",
		"2026-07-16 12:00:00\tidimmu\tthe tale of sir stats and the ewoks on endor",
	}
	raw := `{"entities":[
		{"kind":"location","name":"Spain","speaker":"idimmu","claim":"Idimmu lives in Spain.","confidence":"stated","evidence":"i live in spain","source":"logs/naschat/2026-10-31.md:1"},
		{"kind":"location","name":"London","speaker":"jwnin|hols","claim":"jwnin is considering a weekend in London.","confidence":"stated","evidence":"considering a weekend in London","source":"logs/chill/2026-07-28.md:2"},
		{"kind":"persona","name":"Sir Stats","speaker":"idimmu","claim":"Sir Stats fought the ewoks on Endor.","confidence":"stated","evidence":"sir stats and the ewoks","source":"logs/chill/2026-07-16.md:4"}
	],"relations":[
		{"relation":"lives_in","fromKind":"person","fromName":"idimmu","toKind":"location","toName":"Spain","speaker":"idimmu","claim":"Idimmu lives in Spain.","confidence":"stated","evidence":"i live in spain","source":"logs/naschat/2026-10-31.md:1"},
		{"relation":"visiting","fromKind":"person","fromName":"jwnin|hols","toKind":"location","toName":"London","speaker":"jwnin|hols","claim":"jwnin is considering a weekend in London.","confidence":"stated","evidence":"considering a weekend in London","source":"logs/chill/2026-07-28.md:2"},
		{"relation":"ignores","fromKind":"person","fromName":"jwnin|hols","toKind":"person","toName":"face","speaker":"jwnin|hols","claim":"jwnin ignores face.","confidence":"stated","evidence":"i might reset my ignore list","source":"logs/chill/2026-07-28.md:3"}
	]}`
	ents, rels := acceptEntities(lines, lineSpan{From: 0, To: len(lines)}, raw)
	if len(rels) != 2 {
		t.Fatalf("relations %+v", rels)
	}
	if err := storeEntities(dir, ents, rels); err != nil {
		t.Fatal(err)
	}
	if err := storeEntities(dir, ents, rels); err != nil {
		t.Fatal(err)
	}
	spain, err := os.ReadFile(filepath.Join(dir, "entities", "location", "spain.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spain), "lives in Spain") {
		t.Fatalf("spain %s", spain)
	}
	london, err := os.ReadFile(filepath.Join(dir, "entities", "location", "london.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(london), "considering a weekend in London") || !strings.Contains(string(london), "as of 2026-07-28") || strings.Contains(string(london), "is in London now") {
		t.Fatalf("london %s", london)
	}
	persona, err := os.ReadFile(filepath.Join(dir, "concepts", "sir-stats.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(persona), "ewoks on Endor") || !strings.Contains(string(persona), "EPISODE ONE") {
		t.Fatalf("persona %s", persona)
	}
	if _, err := os.Stat(filepath.Join(dir, "people", "stats.md")); !os.IsNotExist(err) {
		t.Fatal("sir stats was written onto the nick")
	}
	if _, err := os.Stat(filepath.Join(dir, "entities", "persona", "sir_stats.md")); !os.IsNotExist(err) {
		t.Fatal("second sir stats note")
	}
	stored, err := os.ReadFile(filepath.Join(dir, "relations.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(stored), "\n") != 2 || strings.Contains(string(stored), "face") {
		t.Fatalf("relations %s", stored)
	}
	packed := packReply(dir, dir, "where is jwnin", "#chill", nil, time.Now().UTC(), "")
	if !strings.Contains(packed, "considering a weekend in London") || !strings.Contains(packed, "2026-07-28") {
		t.Fatalf("packed %s", packed)
	}
	stats := packReply(dir, dir, "how is stats", "#chill", nil, time.Now().UTC(), "")
	if strings.Contains(stats, "ewoks") {
		t.Fatalf("stats question included the persona: %s", stats)
	}
	sir := packReply(dir, dir, "who is sir stats", "#chill", nil, time.Now().UTC(), "")
	if !strings.Contains(sir, "ewoks on Endor") || strings.Contains(sir, "### stats\n") {
		t.Fatalf("sir stats packing: %s", sir)
	}
}

func TestEntitiesKeepMumAndDog(t *testing.T) {
	dir := t.TempDir()
	lines := []string{
		"2026-07-28 11:19:09\tidimmu\tmy mum had the same guy phone her 4 years apart to fleece her out of £40k in a btc scam",
		"2026-07-28 11:21:22\tface\ti was trying to talk my mum through uninstalling something on her laptop",
		"2026-08-03 14:45:02\tidimmu\tthats better than my personal favourite 'your mum owes my dog fuck money'",
		"2026-05-01 19:34:13\tmelonhead\tmy mom talks to her phone all the time",
	}
	raw := `{"entities":[
		{"kind":"relationship","name":"mum","aliases":["my mum"],"speaker":"idimmu","claim":"idimmu's mum was phoned in a btc scam.","confidence":"stated","evidence":"my mum had the same guy","source":"logs/naschat/2026-07-28.md:1"},
		{"kind":"relationships","name":"face mum","aliases":["my mum"],"speaker":"face","claim":"face talked his mum through uninstalling something.","confidence":"stated","evidence":"talk my mum through","source":"logs/naschat/2026-07-28.md:2"},
		{"kind":"relationship","name":"idimmu's dog","aliases":["my dog"],"speaker":"idimmu","claim":"idimmu has a dog.","confidence":"stated","evidence":"your mum owes my dog","source":"logs/naschat/2026-08-03.md:3"},
		{"kind":"relationship","name":"melonhead's mom","aliases":["my mom"],"speaker":"melonhead","claim":"melonhead's mom talks to her phone.","confidence":"stated","evidence":"my mom talks","source":"logs/chill/2026-05-01.md:4"},
		{"kind":"relationship","name":"your mum","aliases":["your mum"],"speaker":"idimmu","claim":"someone's mum owes money.","confidence":"stated","evidence":"your mum owes","source":"logs/naschat/2026-08-03.md:3"}
	],"relations":[]}`
	ents, _ := acceptEntities(lines, lineSpan{From: 0, To: len(lines)}, raw)
	if len(ents) != 4 {
		t.Fatalf("kept %+v", ents)
	}
	if err := storeEntities(dir, ents, nil); err != nil {
		t.Fatal(err)
	}
	mum, err := os.ReadFile(filepath.Join(dir, "entities", "relationship", "idimmu_s_mum.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mum), "btc scam") {
		t.Fatalf("mum %s", mum)
	}
	faceMum, err := os.ReadFile(filepath.Join(dir, "entities", "relationship", "face_s_mum.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(faceMum), "uninstalling") {
		t.Fatalf("face mum %s", faceMum)
	}
	if _, err := os.Stat(filepath.Join(dir, "entities", "relationship", "melonhead_s_mom.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "entities", "relationship", "idimmu_s_dog.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "entities", "relationship", "your_mum.md")); !os.IsNotExist(err) {
		t.Fatal("insult kept as a relationship")
	}
	packed := packReply(dir, dir, "what about idimmu's mum", "#naschat", nil, time.Now().UTC(), "")
	if !strings.Contains(packed, "btc scam") || strings.Contains(packed, "uninstalling") {
		t.Fatalf("packed %s", packed)
	}
	asked := packReply(dir, dir, "what do you know about idimmu and his mum", "#naschat", nil, time.Now().UTC(), "")
	if !strings.Contains(asked, "btc scam") {
		t.Fatalf("nick and role packing: %s", asked)
	}
}

func TestEntitySinceRereadsAFinishedDay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "naschat", "2026-12-18.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	line := "2026-12-18 11:19:09\tidimmu\tmy mum had the same guy phone her\n"
	if err := os.WriteFile(path, []byte(line), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "luna-checkpoint.json"), []byte("{\"files\":[\"logs/naschat/2026-12-18.md\"],\"fileIndex\":1,\"line\":0,\"done\":true}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "entity-pending.json"), []byte("{\"line\":{\"logs/naschat/2026-12-18.md\":1}}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	chat := func(context.Context, string, string) (string, error) {
		return `{"entities":[{"kind":"relationship","name":"mum","aliases":["my mum"],"speaker":"idimmu","claim":"idimmu's mum was phoned.","confidence":"stated","evidence":"my mum had the same guy","source":"logs/naschat/2026-12-18.md:1"}],"relations":[]}`, nil
	}
	opt := enrichOptions{Window: 1000, Overlap: 0.15, Ratio: 1}
	if err := enrichEntitiesSince(context.Background(), dir, "2026-12-18", opt, chat); err != nil {
		t.Fatal(err)
	}
	note, err := os.ReadFile(filepath.Join(dir, "entities", "relationship", "idimmu_s_mum.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(note), "mum was phoned") {
		t.Fatalf("note %s", note)
	}
}

func TestEntityEnrichLeavesPersonFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "wdma", "2026-11-12.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("2026-11-12 01:00:00\tBelgarath\tnothing durable in this line today\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	checkpoint := []byte("{\"files\":[\"logs/wdma/2026-11-12.md\"],\"fileIndex\":1,\"line\":0,\"done\":true}\n")
	if err := os.WriteFile(filepath.Join(dir, "luna-checkpoint.json"), checkpoint, 0o640); err != nil {
		t.Fatal(err)
	}
	knowledge := []byte("{\"nick\":\"belgarath\",\"claim\":\"Has a daughter.\",\"confidence\":\"stated\",\"evidence\":\"daughter\",\"source\":\"logs/wdma/2026-11-12.md:1\"}\n")
	if err := os.WriteFile(filepath.Join(dir, "knowledge.jsonl"), knowledge, 0o640); err != nil {
		t.Fatal(err)
	}
	chat := func(context.Context, string, string) (string, error) {
		return `{"entities":[],"relations":[]}`, nil
	}
	opt := enrichOptions{Window: 1000, Overlap: 0.15, Ratio: 1}
	if err := enrichEntities(context.Background(), dir, opt, chat); err != nil {
		t.Fatal(err)
	}
	gotCheckpoint, err := os.ReadFile(filepath.Join(dir, "luna-checkpoint.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotCheckpoint) != string(checkpoint) {
		t.Fatalf("person checkpoint changed: %s", gotCheckpoint)
	}
	gotKnowledge, err := os.ReadFile(filepath.Join(dir, "knowledge.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotKnowledge) != string(knowledge) {
		t.Fatalf("knowledge changed: %s", gotKnowledge)
	}
	if _, err := os.Stat(filepath.Join(dir, "entity-checkpoint.json")); err != nil {
		t.Fatal(err)
	}
	if err := enrichEntitiesPending(context.Background(), dir, opt, chat); err != nil {
		t.Fatal(err)
	}
}
