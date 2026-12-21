package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type catchupFile struct {
	Path   string `json:"path"`
	Before int    `json:"before"`
	After  int    `json:"after"`
	Census int    `json:"census"`
}

type catchupMarks struct {
	Files []catchupFile `json:"files"`
}

type catchupResult struct {
	Appended   int
	Created    int
	Mismatches []string
}

func catchupMarkPath(root string) string {
	return filepath.Join(root, "catchup-lines.json")
}

func readCatchupMarks(root string) (map[string]catchupFile, error) {
	raw, err := os.ReadFile(catchupMarkPath(root))
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]catchupFile{}, nil
		}

		return nil, err
	}
	var doc catchupMarks
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make(map[string]catchupFile, len(doc.Files))
	for _, file := range doc.Files {
		out[file.Path] = file
	}

	return out, nil
}

func writeCatchupMarks(root string, marks map[string]catchupFile) error {
	files := make([]catchupFile, 0, len(marks))
	for _, file := range marks {
		files = append(files, file)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	raw, err := json.MarshalIndent(catchupMarks{Files: files}, "", "  ")
	if err != nil {
		return err
	}

	return writeAtomic(catchupMarkPath(root), append(raw, '\n'), 0o640)
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)

		return err
	}

	return nil
}

func catchupChannel(channel string) bool {
	switch strings.ToLower(channel) {
	case "#chill", "#naschat", "#wdma":
		return true
	default:
		return false
	}
}

func catchupWeechat(root string, logs []string, until time.Time) (catchupResult, error) {
	if until.IsZero() {
		now := time.Now().UTC()
		until = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	}
	marks, err := readCatchupMarks(root)
	if err != nil {
		return catchupResult{}, err
	}
	vault, err := OpenVault(root)
	if err != nil {
		return catchupResult{}, err
	}
	defer vault.Close()
	vault.SetBatch(true)

	var result catchupResult
	state := &catchupState{
		existed: map[string]bool{},
		frozen:  map[string]bool{},
		dirty:   map[string]struct{}{},
	}
	for _, path := range logs {
		channel := channelFromWeechatName(path)
		if !catchupChannel(channel) {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			return result, err
		}
		err = catchupFileLog(vault, channel, f, until, marks, &result, state)
		f.Close()
		if err != nil {
			return result, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := vault.writeCatchupPeople(state); err != nil {
		return result, err
	}
	if err := writeCatchupMarks(root, marks); err != nil {
		return result, err
	}
	for _, mismatch := range result.Mismatches {
		log.Printf("catchup mismatch %s", mismatch)
	}
	log.Printf("catchup appended %d lines, created %d files, %d mismatches", result.Appended, result.Created, len(result.Mismatches))

	return result, nil
}

type catchupState struct {
	existed map[string]bool
	frozen  map[string]bool
	dirty   map[string]struct{}
}

func catchupFileLog(vault *Vault, channel string, src *os.File, until time.Time, marks map[string]catchupFile, result *catchupResult, state *catchupState) error {
	var day string
	var batch []weechatLine
	flush := func() error {
		if day == "" {
			return nil
		}
		err := catchupDay(vault, channel, day, batch, marks, result, state)
		batch = nil

		return err
	}
	_, err := readWeechat(src, func(line weechatLine) error {
		if !line.Time.Before(until) {
			return nil
		}
		next := line.Time.Format("2006-01-02")
		if day != "" && next != day {
			if err := flush(); err != nil {
				return err
			}
		}
		day = next
		batch = append(batch, line)

		return nil
	})
	if err != nil {
		return err
	}

	return flush()
}

func catchupDay(vault *Vault, channel, day string, lines []weechatLine, marks map[string]catchupFile, result *catchupResult, state *catchupState) error {
	slug := channelSlug(channel)
	rel := "logs/" + slug + "/" + day + ".md"
	path := filepath.Join(vault.root, filepath.FromSlash(rel))
	existing, err := readVaultLog(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		existing = nil
	}
	if len(existing) > len(lines) || !prefixMatches(existing, lines) {
		result.Mismatches = append(result.Mismatches, rel)

		return nil
	}
	tail := lines[len(existing):]
	mark, seen := marks[rel]
	if !seen {
		mark = catchupFile{Path: rel, Before: len(existing), After: len(existing), Census: len(existing)}
	}
	if len(tail) == 0 {
		if seen && mark.Census < len(existing) {
			if err := replayCensus(vault, channel, existing[mark.Census:], mark.Census, state); err != nil {
				return err
			}
			if err := vault.writeCatchupPeople(state); err != nil {
				return err
			}
			mark.Census = len(existing)
			mark.After = len(existing)
			marks[rel] = mark

			return writeCatchupMarks(vault.root, marks)
		}

		return nil
	}
	if !seen {
		mark.Before = len(existing)
		mark.After = len(existing)
		mark.Census = len(existing)
		marks[rel] = mark
		if err := writeCatchupMarks(vault.root, marks); err != nil {
			return err
		}
	}
	key := slug + "/" + day
	vault.rawLines[key] = len(existing)
	if err := applyLines(vault, channel, tail, state); err != nil {
		return err
	}
	if err := vault.flushDay(key); err != nil {
		return err
	}
	if err := vault.writeCatchupPeople(state); err != nil {
		return err
	}
	if !seen {
		mark.Before = len(existing)
	}
	mark.After = len(existing) + len(tail)
	mark.Census = mark.After
	marks[rel] = mark
	if err := writeCatchupMarks(vault.root, marks); err != nil {
		return err
	}
	result.Appended += len(tail)
	if len(existing) == 0 {
		result.Created++
	}
	log.Printf("catchup %s +%d lines", rel, len(tail))

	return nil
}

func prefixMatches(existing []string, lines []weechatLine) bool {
	if len(existing) > len(lines) {
		return false
	}
	for i, have := range existing {
		if have != lines[i].Raw {
			return false
		}
	}

	return true
}

func applyLines(vault *Vault, channel string, lines []weechatLine, state *catchupState) error {
	for _, line := range lines {
		if line.Nick != "" {
			vault.preloadPerson(line.Nick, state)
		}
		if line.NewNick != "" {
			vault.preloadPerson(line.NewNick, state)
		}
		if err := vault.record(channel, line); err != nil {
			return err
		}
		if slug := slugNick(line.Nick); slug != "" && !state.frozen[slug] {
			state.dirty[slug] = struct{}{}
		}
		if slug := slugNick(line.NewNick); slug != "" && !state.frozen[slug] {
			state.dirty[slug] = struct{}{}
		}
	}

	return nil
}

func replayCensus(vault *Vault, channel string, raws []string, already int, state *catchupState) error {
	vault.censusOnly = true
	defer func() { vault.censusOnly = false }()
	var lines []weechatLine
	seeded := false
	for _, raw := range raws {
		line, err := parseWeechatLine(raw)
		if err != nil {
			continue
		}
		if !seeded {
			vault.rawLines[channelSlug(channel)+"/"+line.Time.Format("2006-01-02")] = already
			seeded = true
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil
	}

	return applyLines(vault, channel, lines, state)
}

func (v *Vault) flushDay(key string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	w := v.writers[key]
	if w == nil {
		return nil
	}

	return w.Flush()
}

func (v *Vault) preloadPerson(nick string, state *catchupState) {
	slug := slugNick(nick)
	if slug == "" {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.people[slug]; ok {
		return
	}
	if state.frozen[slug] {
		return
	}
	path := filepath.Join(v.root, "people", slug+".md")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		state.existed[slug] = false
		v.person(nick)

		return
	}
	if err != nil {
		state.frozen[slug] = true
		log.Printf("catchup leave %s unread: %v", slug, err)

		return
	}
	rec, err := parsePersonNote(string(raw), stripModePrefix(nick))
	if err != nil {
		state.frozen[slug] = true
		log.Printf("catchup leave %s unchanged: %v", slug, err)

		return
	}
	v.people[slug] = rec
	state.existed[slug] = true
}

func (v *Vault) writeCatchupPeople(state *catchupState) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	names := make([]string, 0, len(state.dirty))
	for name := range state.dirty {
		if state.frozen[name] || v.people[name] == nil {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	var created []string
	for _, name := range names {
		rec := v.people[name]
		path := filepath.Join(v.root, "people", name+".md")
		if state.existed[name] {
			if err := updatePersonNote(path, rec); err != nil {
				return err
			}
			continue
		}
		if err := os.WriteFile(path, []byte(renderPerson(rec)), 0o640); err != nil {
			return err
		}
		state.existed[name] = true
		created = append(created, name)
	}
	for _, name := range names {
		delete(state.dirty, name)
	}

	return appendPeopleIndex(v.root, created)
}

func appendPeopleIndex(root string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	path := filepath.Join(root, "index.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}

		return err
	}
	text := string(raw)
	var extra strings.Builder
	for _, name := range names {
		link := "[[people/" + name + "]]"
		if strings.Contains(text, link) {
			continue
		}
		fmt.Fprintf(&extra, "- %s\n", link)
	}
	if extra.Len() == 0 {
		return nil
	}

	return os.WriteFile(path, []byte(text+extra.String()), 0o640)
}

var (
	personMessageLine = regexp.MustCompile(`(?m)^- stated: (\d+) messages in (\S+), first (\S+), last (\S+) \(confidence: stated\)`)
	personCensusLine  = regexp.MustCompile(`(?m)^- stated: (\d+) joins, (\d+) quits, (\d+) mode lines \(confidence: stated\)`)
	personHostLine    = regexp.MustCompile("(?m)^- stated: hostmask `([^`]+)` \\(confidence: stated\\)")
	personNickLine    = regexp.MustCompile(`(?m)^- stated: nick change (.+) \(confidence: stated\)`)
)

func parsePersonNote(text, nick string) (*personRec, error) {
	if !strings.Contains(text, "## Observations\n") {
		return nil, fmt.Errorf("no observations section")
	}
	rec := &personRec{
		Nick:      nick,
		Nicks:     map[string]struct{}{},
		Hostmasks: map[string]struct{}{},
		Channels:  map[string]struct{}{},
		Messages:  map[string]int{},
		FirstMsg:  map[string]string{},
		LastMsg:   map[string]string{},
	}
	front, _, ok := strings.Cut(text, "\n---\n")
	if !ok {
		return nil, fmt.Errorf("no frontmatter")
	}
	section := ""
	for _, line := range strings.Split(front, "\n") {
		switch {
		case line == "nicks:" || line == "channels:":
			section = line
		case strings.HasPrefix(line, "  - ") && section == "nicks:":
			rec.Nicks[unquoteYAML(strings.TrimPrefix(line, "  - "))] = struct{}{}
		case strings.HasPrefix(line, "  - ") && section == "channels:":
			rec.Channels[unquoteYAML(strings.TrimPrefix(line, "  - "))] = struct{}{}
		case strings.HasPrefix(line, "first_seen:"):
			rec.FirstSeen = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(line, "first_seen:")))
			section = ""
		case strings.HasPrefix(line, "last_seen:"):
			rec.LastSeen = unquoteYAML(strings.TrimSpace(strings.TrimPrefix(line, "last_seen:")))
			section = ""
		default:
			if !strings.HasPrefix(line, "  ") {
				section = ""
			}
		}
	}
	obs := text[strings.Index(text, "## Observations\n"):]
	if !personCensusLine.MatchString(obs) {
		return nil, fmt.Errorf("no census line")
	}
	for _, line := range strings.Split(obs, "\n") {
		if m := personMessageLine.FindStringSubmatch(line); m != nil {
			var n int
			fmt.Sscan(m[1], &n)
			rec.Messages[m[2]] = n
			rec.FirstMsg[m[2]] = m[3]
			rec.LastMsg[m[2]] = m[4]
			rec.Channels[m[2]] = struct{}{}
			continue
		}
		if m := personCensusLine.FindStringSubmatch(line); m != nil {
			fmt.Sscan(m[1], &rec.Joins)
			fmt.Sscan(m[2], &rec.Quits)
			fmt.Sscan(m[3], &rec.Modes)
			continue
		}
		if m := personHostLine.FindStringSubmatch(line); m != nil {
			rec.Hostmasks[m[1]] = struct{}{}
			continue
		}
		if m := personNickLine.FindStringSubmatch(line); m != nil {
			rec.NickChanges = append(rec.NickChanges, m[1])
		}
	}
	if nick != "" {
		rec.Nicks[nick] = struct{}{}
	}

	return rec, nil
}

func unquoteYAML(value string) string {
	return strings.Trim(strings.TrimSpace(value), `"`)
}

func updatePersonNote(path string, rec *personRec) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(raw)
	text = replaceFrontLine(text, "first_seen:", fmt.Sprintf("first_seen: %q", rec.FirstSeen))
	text = replaceFrontLine(text, "last_seen:", fmt.Sprintf("last_seen: %q", rec.LastSeen))
	total := 0
	for _, n := range rec.Messages {
		total += n
	}
	text = replaceFrontLine(text, "message_count:", fmt.Sprintf("message_count: %d", total))
	text = insertYAMLList(text, "nicks:", sortedSet(rec.Nicks))
	text = insertYAMLList(text, "channels:", sortedSet(rec.Channels))
	next, err := replaceObservations(text, rec)
	if err != nil {
		return err
	}

	return os.WriteFile(path, []byte(next), 0o640)
}

func replaceFrontLine(text, key, line string) string {
	rows := strings.Split(text, "\n")
	for i, row := range rows {
		if strings.HasPrefix(row, key) {
			rows[i] = line
			break
		}
	}

	return strings.Join(rows, "\n")
}

func insertYAMLList(text, key string, values []string) string {
	rows := strings.Split(text, "\n")
	start := -1
	for i, row := range rows {
		if row == key {
			start = i
			break
		}
	}
	if start < 0 {
		return text
	}
	have := map[string]struct{}{}
	end := start + 1
	for end < len(rows) && strings.HasPrefix(rows[end], "  - ") {
		have[unquoteYAML(strings.TrimPrefix(rows[end], "  - "))] = struct{}{}
		end++
	}
	var extra []string
	for _, value := range values {
		if _, ok := have[value]; ok || value == "" {
			continue
		}
		extra = append(extra, fmt.Sprintf("  - %q", value))
	}
	if len(extra) == 0 {
		return text
	}
	out := append([]string{}, rows[:end]...)
	out = append(out, extra...)
	out = append(out, rows[end:]...)

	return strings.Join(out, "\n")
}

func replaceObservations(text string, rec *personRec) (string, error) {
	start := strings.Index(text, "## Observations\n")
	if start < 0 {
		return "", fmt.Errorf("no observations section")
	}
	body := text[start+len("## Observations\n"):]
	next := strings.Index(body, "\n## ")
	var rest string
	if next >= 0 {
		rest = body[next:]
		body = body[:next]
	}
	var extra []string
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || personMessageLine.MatchString(trim) || personCensusLine.MatchString(trim) || personHostLine.MatchString(trim) || personNickLine.MatchString(trim) {
			continue
		}
		extra = append(extra, line)
	}
	var b strings.Builder
	b.WriteString(text[:start])
	b.WriteString("## Observations\n\n")
	b.WriteString(renderObservations(rec))
	for _, line := range extra {
		b.WriteString(line)
		if !strings.HasSuffix(line, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString(rest)

	return b.String(), nil
}

func renderObservations(rec *personRec) string {
	var obs strings.Builder
	if len(rec.Hostmasks) == 0 && len(rec.Messages) == 0 && len(rec.NickChanges) == 0 {
		obs.WriteString("- No hostmask or message was recorded for this nick.\n")
	}
	for _, mask := range sortedSet(rec.Hostmasks) {
		fmt.Fprintf(&obs, "- stated: hostmask `%s` (confidence: stated)\n", mask)
	}
	channels := make([]string, 0, len(rec.Messages))
	for channel := range rec.Messages {
		channels = append(channels, channel)
	}
	sort.Strings(channels)
	for _, channel := range channels {
		fmt.Fprintf(&obs, "- stated: %d messages in %s, first %s, last %s (confidence: stated)\n", rec.Messages[channel], channel, rec.FirstMsg[channel], rec.LastMsg[channel])
	}
	fmt.Fprintf(&obs, "- stated: %d joins, %d quits, %d mode lines (confidence: stated)\n", rec.Joins, rec.Quits, rec.Modes)
	for _, change := range rec.NickChanges {
		fmt.Fprintf(&obs, "- stated: nick change %s (confidence: stated)\n", change)
	}

	return obs.String()
}
