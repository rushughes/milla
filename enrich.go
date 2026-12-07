package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type enrichOptions struct {
	Window     int
	Overlap    float64
	MaxWindows int
	Ratio      float64
	Only       string
	Backfill   bool
}

const (
	maxFactsPerNick   = 4
	maxFactsPerWindow = 25
	missedSpeakerMin  = 4
)

func lineCosts(lines []string, ratio float64) []int {
	if ratio <= 0 {
		ratio = 1.0 / 3.0
	}
	costs := make([]int, len(lines))
	for i, line := range lines {
		costs[i] = int(ratio*float64(len(line)) + 0.999)
		if costs[i] < 1 {
			costs[i] = 1
		}
	}

	return costs
}

func readVaultLog(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var lines []string
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}

	return lines, sc.Err()
}

func contextExceeded(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())

	return strings.Contains(s, "context") || strings.Contains(s, "n_ctx") || strings.Contains(s, "too many tokens")
}

func enrichVault(ctx context.Context, root string, opt enrichOptions, chat ChatFunc) error {
	if opt.Backfill && opt.Only != "" {
		return fmt.Errorf("backfill and only cannot be combined")
	}
	if opt.Window <= 0 {
		opt.Window = 8192
	}
	if opt.Backfill {
		if err := backfillParsed(ctx, root, opt, chat); err != nil {
			return err
		}
	}
	if opt.Overlap <= 0 || opt.Overlap >= 1 {
		opt.Overlap = 0.15
	}
	cp, err := readCheckpoint(root)
	if opt.Only != "" {
		cp = lunaCheckpoint{Files: []string{opt.Only}}
		err = nil
	} else if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		cp = lunaCheckpoint{Files: rawLogFiles(root)}
	}
	if len(cp.Files) == 0 {
		cp.Files = rawLogFiles(root)
	}
	if opt.Only == "" && cp.Done {
		log.Print("enrich already finished")
		return nil
	}
	if cp.FileIndex == 0 && cp.Line == 0 {
		cp.Window = opt.Window
		cp.Overlap = opt.Overlap
	}
	if cp.Window <= 0 {
		cp.Window = opt.Window
	}
	if cp.Overlap <= 0 || cp.Overlap >= 1 {
		cp.Overlap = opt.Overlap
	}
	overlap := int(float64(cp.Window) * cp.Overlap)
	if overlap < 0 || overlap >= cp.Window {
		overlap = 0
	}
	windows := 0
	for cp.FileIndex < len(cp.Files) {
		rel := cp.Files[cp.FileIndex]
		lines, err := readVaultLog(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		costs := lineCosts(lines, opt.Ratio)
		spans, err := windowsFromCosts(costs, cp.Window, overlap)
		if err != nil {
			return err
		}
		for _, span := range spans {
			if span.To <= cp.Line {
				continue
			}
			kept, err := enrichSpan(ctx, root, rel, lines, span, chat)
			if err != nil {
				return err
			}
			cp.Line = span.To
			if err := saveEnrichCheckpoint(root, cp, opt.Only); err != nil {
				return err
			}
			windows++
			log.Printf("enrich %s lines %d-%d kept %d (%d/%d files)", rel, span.From+1, span.To, kept, cp.FileIndex+1, len(cp.Files))
			if opt.MaxWindows > 0 && windows >= opt.MaxWindows {
				return nil
			}
		}
		cp.FileIndex++
		cp.Line = 0
		if err := saveEnrichCheckpoint(root, cp, opt.Only); err != nil {
			return err
		}
	}
	cp.Done = true

	return saveEnrichCheckpoint(root, cp, opt.Only)
}

func saveEnrichCheckpoint(root string, cp lunaCheckpoint, only string) error {
	if only != "" {
		return nil
	}

	return writeCheckpoint(root, cp)
}

func enrichSpan(ctx context.Context, root, rel string, lines []string, span lineSpan, chat ChatFunc) (int, error) {
	kept, err := oneWindow(ctx, root, rel, lines, span, chat)
	if err == nil || !contextExceeded(err) || span.To-span.From < 2 {
		return kept, err
	}
	mid := span.From + (span.To-span.From)/2
	log.Printf("enrich splitting %s %d-%d after context limit", rel, span.From+1, span.To)
	left, err := enrichSpan(ctx, root, rel, lines, lineSpan{From: span.From, To: mid}, chat)
	if err != nil {
		return left, err
	}
	right, err := enrichSpan(ctx, root, rel, lines, lineSpan{From: mid, To: span.To}, chat)

	return left + right, err
}

func decodeObservations(raw string) ([]observation, bool) {
	cleaned := stripThink(raw)
	var doc observationDoc
	if err := json.Unmarshal([]byte(extractJSON(cleaned)), &doc); err == nil {
		return doc.Observations, true
	}

	return salvageObservations(cleaned), false
}

func salvageObservations(raw string) []observation {
	var out []observation
	rest := raw
	for len(rest) > 0 {
		i := strings.IndexByte(rest, '{')
		if i < 0 {
			break
		}
		rest = rest[i:]
		dec := json.NewDecoder(strings.NewReader(rest))
		var obs observation
		if err := dec.Decode(&obs); err == nil && obs.Nick != "" && obs.Claim != "" && obs.Evidence != "" && obs.Source != "" {
			out = append(out, obs)
			off := int(dec.InputOffset())
			if off < 1 || off > len(rest) {
				rest = rest[1:]
				continue
			}
			rest = rest[off:]
			continue
		}
		rest = rest[1:]
	}

	return out
}

func oneWindow(ctx context.Context, root, rel string, lines []string, span lineSpan, chat ChatFunc) (int, error) {
	raw, err := completeChat(ctx, chat, factSystemPrompt, windowPrompt(rel, lines, span, nil))
	if err != nil {
		return 0, err
	}
	kept := acceptObservations(root, rel, lines, span, raw)
	missed := speakersNeedingFacts(lines, span, kept)
	if len(missed) > 0 {
		follow, err := completeChat(ctx, chat, missedSpeakerPrompt, windowPrompt(rel, lines, span, missed))
		if err != nil {
			log.Printf("enrich follow-up %s %d-%d: %v", rel, span.From+1, span.To, err)
		} else {
			extra := acceptObservations(root, rel, lines, span, follow)
			log.Printf("enrich follow-up %s %d-%d kept %d for %s", rel, span.From+1, span.To, len(extra), strings.Join(missed, ", "))
			kept = limitObservations(append(kept, extra...))
		}
	}
	if err := storeObservations(root, kept); err != nil {
		return 0, err
	}

	return len(kept), nil
}

func completeChat(ctx context.Context, chat ChatFunc, system, user string) (string, error) {
	var raw string
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		raw, err = chat(ctx, system, user)
		if err == nil || contextExceeded(err) || attempt == 3 {
			break
		}
		time.Sleep(time.Duration(attempt) * time.Second)
	}

	return raw, err
}

func windowPrompt(rel string, lines []string, span lineSpan, missed []string) string {
	want := map[string]struct{}{}
	for _, nick := range missed {
		want[strings.ToLower(nick)] = struct{}{}
	}
	var b strings.Builder
	if len(missed) == 0 {
		b.WriteString("Each line is preceded by its citation. Copy evidence exactly from that line.\n")
	} else {
		fmt.Fprintf(&b, "Each line is preceded by its citation. Copy evidence exactly from that line. Speakers still needing facts: %s.\n", strings.Join(missed, ", "))
	}
	for i := span.From; i < span.To && i < len(lines); i++ {
		if len(want) > 0 && !promptIncludesLine(lines, span, want, i) {
			continue
		}
		fmt.Fprintf(&b, "%s:%d %s\n", rel, i+1, lines[i])
	}

	return b.String()
}

func promptIncludesLine(lines []string, span lineSpan, want map[string]struct{}, i int) bool {
	if _, ok := want[strings.ToLower(lineSpeaker(lines[i]))]; ok {
		return true
	}
	if i+1 < span.To && i+1 < len(lines) {
		_, next := want[strings.ToLower(lineSpeaker(lines[i+1]))]
		return next
	}

	return false
}

func acceptObservations(root, rel string, lines []string, span lineSpan, raw string) []observation {
	found, parsed := decodeObservations(raw)
	if !parsed {
		snippet := strings.TrimSpace(raw)
		if len(snippet) > 180 {
			snippet = snippet[:180]
		}
		log.Printf("enrich %s %d-%d: salvaged %d observations from broken json: %s", rel, span.From+1, span.To, len(found), snippet)
	}
	var kept []observation
	dropped := 0
	for _, obs := range found {
		if keepObservation(root, lines, span, obs) {
			kept = append(kept, obs)
			continue
		}
		dropped++
	}
	if dropped > 0 {
		log.Printf("enrich %s %d-%d dropped %d uncited claims", rel, span.From+1, span.To, dropped)
	}

	return limitObservations(kept)
}

func limitObservations(list []observation) []observation {
	seen := map[string]struct{}{}
	var unique []observation
	for _, obs := range list {
		key := strings.ToLower(stripModePrefix(obs.Nick)) + "\x00" + strings.ToLower(obs.Claim)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, obs)
	}
	byNick := map[string][]observation{}
	var order []string
	for _, obs := range unique {
		nick := strings.ToLower(stripModePrefix(obs.Nick))
		if _, ok := byNick[nick]; !ok {
			order = append(order, nick)
		}
		if len(byNick[nick]) < maxFactsPerNick {
			byNick[nick] = append(byNick[nick], obs)
		}
	}
	var out []observation
	for len(out) < maxFactsPerWindow {
		added := false
		for _, nick := range order {
			if len(byNick[nick]) == 0 {
				continue
			}
			out = append(out, byNick[nick][0])
			byNick[nick] = byNick[nick][1:]
			added = true
			if len(out) >= maxFactsPerWindow {
				break
			}
		}
		if !added {
			break
		}
	}

	return out
}

func speakersNeedingFacts(lines []string, span lineSpan, kept []observation) []string {
	covered := map[string]bool{}
	for _, obs := range kept {
		covered[strings.ToLower(stripModePrefix(obs.Nick))] = true
	}
	counts := map[string]int{}
	long := map[string]bool{}
	var order []string
	for i := span.From; i < span.To && i < len(lines); i++ {
		nick := lineSpeaker(lines[i])
		if nick == "" || nick == "-->" || nick == "<--" || nick == "--" {
			continue
		}
		key := strings.ToLower(nick)
		if counts[key] == 0 {
			order = append(order, nick)
		}
		counts[key]++
		msg := lineMessage(lines[i])
		lower := strings.ToLower(msg)
		if len(msg) >= 24 && !strings.HasPrefix(lower, "title:") && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			long[key] = true
		}
	}
	var missed []string
	for _, nick := range order {
		key := strings.ToLower(nick)
		if covered[key] || counts[key] < missedSpeakerMin || !long[key] {
			continue
		}
		missed = append(missed, nick)
	}

	return missed
}

func lineMessage(line string) string {
	parts := strings.Split(line, "\t")
	if len(parts) < 3 {
		return strings.TrimSpace(line)
	}

	return strings.TrimSpace(parts[len(parts)-1])
}

type backfillCursor struct {
	FileIndex int  `json:"fileIndex"`
	Line      int  `json:"line"`
	Done      bool `json:"done"`
}

func backfillPath(root string) string {
	return filepath.Join(root, "luna-backfill.json")
}

func readBackfill(root string) (backfillCursor, error) {
	raw, err := os.ReadFile(backfillPath(root))
	if err != nil {
		return backfillCursor{}, err
	}
	var cur backfillCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return backfillCursor{}, err
	}

	return cur, nil
}

func writeBackfill(root string, cur backfillCursor) error {
	raw, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(backfillPath(root), append(raw, '\n'), 0o640)
}

func backfillParsed(ctx context.Context, root string, opt enrichOptions, chat ChatFunc) error {
	cp, err := readCheckpoint(root)
	if err != nil {
		if os.IsNotExist(err) {
			log.Print("backfill skipped, no checkpoint")
			return nil
		}

		return err
	}
	cur, err := readBackfill(root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if cur.Done {
		log.Print("backfill already finished")
		return nil
	}
	window := cp.Window
	if window <= 0 {
		window = opt.Window
	}
	overlapRatio := cp.Overlap
	if overlapRatio <= 0 || overlapRatio >= 1 {
		overlapRatio = opt.Overlap
	}
	if overlapRatio <= 0 || overlapRatio >= 1 {
		overlapRatio = 0.15
	}
	overlap := int(float64(window) * overlapRatio)
	if overlap < 0 || overlap >= window {
		overlap = 0
	}
	for cur.FileIndex < len(cp.Files) && cur.FileIndex <= cp.FileIndex {
		if cur.FileIndex == cp.FileIndex && cur.Line >= cp.Line {
			break
		}
		rel := cp.Files[cur.FileIndex]
		lines, err := readVaultLog(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		spans, err := windowsFromCosts(lineCosts(lines, opt.Ratio), window, overlap)
		if err != nil {
			return err
		}
		advanced := false
		for _, span := range spans {
			if span.To <= cur.Line {
				continue
			}
			if cur.FileIndex > cp.FileIndex || (cur.FileIndex == cp.FileIndex && span.To > cp.Line) {
				break
			}
			kept, err := enrichSpan(ctx, root, rel, lines, span, chat)
			if err != nil {
				return err
			}
			cur.Line = span.To
			if err := writeBackfill(root, cur); err != nil {
				return err
			}
			advanced = true
			log.Printf("backfill %s lines %d-%d kept %d", rel, span.From+1, span.To, kept)
			if opt.MaxWindows > 0 {
				opt.MaxWindows--
				if opt.MaxWindows == 0 {
					return nil
				}
			}
		}
		if cur.FileIndex < cp.FileIndex {
			cur.FileIndex++
			cur.Line = 0
			if err := writeBackfill(root, cur); err != nil {
				return err
			}
			continue
		}
		if !advanced {
			break
		}
	}
	cur.Done = true
	if err := writeBackfill(root, cur); err != nil {
		return err
	}
	log.Print("backfill finished")

	return nil
}

type dailyCursor struct {
	Day       string   `json:"day"`
	Files     []string `json:"files"`
	FileIndex int      `json:"fileIndex"`
	Line      int      `json:"line"`
	Done      bool     `json:"done"`
}

func dailyPath(root string) string {
	return filepath.Join(root, "luna-daily.json")
}

func readDaily(root string) (dailyCursor, error) {
	raw, err := os.ReadFile(dailyPath(root))
	if err != nil {
		return dailyCursor{}, err
	}
	var cur dailyCursor
	err = json.Unmarshal(raw, &cur)

	return cur, err
}

func writeDaily(root string, cur dailyCursor) error {
	raw, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(dailyPath(root), append(raw, '\n'), 0o640)
}

func dailyFiles(root, day string) []string {
	var files []string
	for _, channel := range []string{"chill", "naschat", "wdma"} {
		rel := "logs/" + channel + "/" + day + ".md"
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			files = append(files, rel)
		}
	}

	return files
}

func enrichDaily(ctx context.Context, root, day string, opt enrichOptions, chat ChatFunc) error {
	if opt.Backfill || opt.Only != "" {
		return fmt.Errorf("daily cannot be combined with backfill or only")
	}
	if opt.Window <= 0 {
		opt.Window = 32768
	}
	if opt.Overlap <= 0 || opt.Overlap >= 1 {
		opt.Overlap = 0.15
	}
	files := dailyFiles(root, day)
	cur, err := readDaily(root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if cur.Day != day || (cur.Done && !sameFiles(cur.Files, files)) {
		cur = dailyCursor{Day: day, Files: files}
	}
	cur.Files = files
	if cur.Done {
		log.Printf("daily %s already finished", day)

		return nil
	}
	overlap := int(float64(opt.Window) * opt.Overlap)
	if overlap < 0 || overlap >= opt.Window {
		overlap = 0
	}
	windows := 0
	for cur.FileIndex < len(cur.Files) {
		rel := cur.Files[cur.FileIndex]
		lines, err := readVaultLog(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		spans, err := windowsFromCosts(lineCosts(lines, opt.Ratio), opt.Window, overlap)
		if err != nil {
			return err
		}
		for _, span := range spans {
			if span.To <= cur.Line {
				continue
			}
			kept, err := enrichSpan(ctx, root, rel, lines, span, chat)
			if err != nil {
				return err
			}
			cur.Line = span.To
			if err := writeDaily(root, cur); err != nil {
				return err
			}
			windows++
			log.Printf("daily %s lines %d-%d kept %d", rel, span.From+1, span.To, kept)
			if opt.MaxWindows > 0 && windows >= opt.MaxWindows {
				return nil
			}
		}
		cur.FileIndex++
		cur.Line = 0
		if err := writeDaily(root, cur); err != nil {
			return err
		}
	}
	cur.Done = true

	return writeDaily(root, cur)
}

func sameFiles(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}
