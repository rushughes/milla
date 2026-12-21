package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

type personRec struct {
	Nick        string
	Nicks       map[string]struct{}
	Hostmasks   map[string]struct{}
	Channels    map[string]struct{}
	FirstSeen   string
	LastSeen    string
	Messages    map[string]int
	FirstMsg    map[string]string
	LastMsg     map[string]string
	Joins       int
	Quits       int
	NickChanges []string
	Modes       int
}

type Vault struct {
	root       string
	mu         sync.Mutex
	people     map[string]*personRec
	writers    map[string]*bufio.Writer
	files      map[string]*os.File
	rawLines   map[string]int
	total      int
	batch      bool
	censusOnly bool
}

type ingestManifest struct {
	Lines  int            `json:"lines"`
	People int            `json:"people"`
	Files  []fileManifest `json:"files"`
}

type fileManifest struct {
	Name  string `json:"name"`
	Lines int    `json:"lines"`
}

func OpenVault(root string) (*Vault, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{abs, filepath.Join(abs, "people"), filepath.Join(abs, "logs")} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
	}

	return &Vault{
		root:     abs,
		people:   map[string]*personRec{},
		writers:  map[string]*bufio.Writer{},
		files:    map[string]*os.File{},
		rawLines: map[string]int{},
	}, nil
}

func (v *Vault) Root() string {
	return v.root
}

func (v *Vault) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	var first error
	for key, w := range v.writers {
		if err := w.Flush(); err != nil && first == nil {
			first = err
		}
		if f := v.files[key]; f != nil {
			if err := f.Close(); err != nil && first == nil {
				first = err
			}
		}
	}
	v.writers = map[string]*bufio.Writer{}
	v.files = map[string]*os.File{}

	return first
}

func slugNick(nick string) string {
	nick = stripModePrefix(strings.TrimSpace(nick))
	var b strings.Builder
	for _, r := range strings.ToLower(nick) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_-[]{}", r) {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	s := strings.Trim(b.String(), "._")
	if s == "" || s == "." || s == ".." || strings.Contains(s, "..") {
		return ""
	}

	return s
}

func (v *Vault) underRoot(path string) error {
	clean := filepath.Clean(path)
	rel, err := filepath.Rel(v.root, clean)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path leaves vault")
	}

	return nil
}

func (v *Vault) personPath(nick string) (string, error) {
	slug := slugNick(nick)
	if slug == "" {
		return "", fmt.Errorf("unsafe nick %q", nick)
	}
	path := filepath.Join(v.root, "people", slug+".md")
	if err := v.underRoot(path); err != nil {
		return "", err
	}

	return path, nil
}

func channelSlug(channel string) string {
	s := slugNick(strings.TrimPrefix(channel, "#"))
	if s == "" {
		return "unknown"
	}

	return s
}

func (v *Vault) record(channel string, line weechatLine) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	day := line.Time.Format("2006-01-02")
	dir := filepath.Join(v.root, "logs", channelSlug(channel))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	path := filepath.Join(dir, day+".md")
	if err := v.underRoot(path); err != nil {
		return err
	}
	key := channelSlug(channel) + "/" + day
	v.rawLines[key]++
	v.total++
	citation := fmt.Sprintf("logs/%s/%s.md:%d", channelSlug(channel), day, v.rawLines[key])
	if !v.censusOnly {
		w, ok := v.writers[key]
		if !ok {
			f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
			if err != nil {
				return err
			}
			v.files[key] = f
			w = bufio.NewWriterSize(f, 256*1024)
			v.writers[key] = w
		}
		if _, err := w.WriteString(line.Raw + "\n"); err != nil {
			return err
		}
		if !v.batch {
			if err := w.Flush(); err != nil {
				return err
			}
		}
	}

	if line.Nick == "" {
		return v.maybeWrite(line)
	}
	rec := v.person(line.Nick)
	stamp := line.Time.UTC().Format(time.RFC3339)
	if rec.FirstSeen == "" || stamp < rec.FirstSeen {
		rec.FirstSeen = stamp
	}
	if stamp > rec.LastSeen {
		rec.LastSeen = stamp
	}
	rec.Channels[channel] = struct{}{}
	switch line.Kind {
	case "msg":
		rec.Messages[channel]++
		if rec.FirstMsg[channel] == "" {
			rec.FirstMsg[channel] = citation
		}
		rec.LastMsg[channel] = citation
	case "join":
		rec.Joins++
		if line.Hostmask != "" {
			rec.Hostmasks[line.Hostmask] = struct{}{}
		}
	case "quit":
		rec.Quits++
		if line.Hostmask != "" {
			rec.Hostmasks[line.Hostmask] = struct{}{}
		}
	case "nick":
		rec.NickChanges = append(rec.NickChanges, stamp+" "+line.Nick+" -> "+line.NewNick+" ("+citation+")")
		if line.NewNick != "" {
			other := v.person(line.NewNick)
			other.Nicks[line.Nick] = struct{}{}
			other.Nicks[line.NewNick] = struct{}{}
			rec.Nicks[line.NewNick] = struct{}{}
			if other.FirstSeen == "" || stamp < other.FirstSeen {
				other.FirstSeen = stamp
			}
			if stamp > other.LastSeen {
				other.LastSeen = stamp
			}
			other.Channels[channel] = struct{}{}
		}
	case "mode":
		rec.Modes++
	}

	return v.maybeWrite(line)
}

func (v *Vault) maybeWrite(line weechatLine) error {
	if v.batch {
		return nil
	}
	if err := v.writePersonLocked(slugNick(line.Nick)); err != nil {
		return err
	}
	if line.NewNick != "" {
		return v.writePersonLocked(slugNick(line.NewNick))
	}

	return nil
}

func (v *Vault) SetBatch(on bool) {
	v.mu.Lock()
	v.batch = on
	v.mu.Unlock()
}

func (v *Vault) writePersonLocked(name string) error {
	if name == "" {
		name = "unknown"
	}
	rec := v.people[name]
	if rec == nil {
		return nil
	}
	path := filepath.Join(v.root, "people", name+".md")
	if err := v.underRoot(path); err != nil {
		return err
	}

	if err := os.WriteFile(path, []byte(renderPerson(rec)), 0o640); err != nil {
		return err
	}

	return restorePerson(v.root, name)
}

func (v *Vault) person(nick string) *personRec {
	key := slugNick(nick)
	if key == "" {
		key = "unknown"
	}
	rec, ok := v.people[key]
	if !ok {
		rec = &personRec{
			Nick:      stripModePrefix(nick),
			Nicks:     map[string]struct{}{},
			Hostmasks: map[string]struct{}{},
			Channels:  map[string]struct{}{},
			Messages:  map[string]int{},
			FirstMsg:  map[string]string{},
			LastMsg:   map[string]string{},
		}
		v.people[key] = rec
	}
	rec.Nicks[stripModePrefix(nick)] = struct{}{}

	return rec
}

func (v *Vault) FlushPeople(sourceFiles []fileManifest) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, w := range v.writers {
		if err := w.Flush(); err != nil {
			return err
		}
	}

	names := make([]string, 0, len(v.people))
	for name := range v.people {
		names = append(names, name)
	}
	sort.Strings(names)

	var index strings.Builder
	index.WriteString("---\ntype: index\nai-first: true\n---\n\n## For future agent\n\nEvery nick below appears in the historic weechat logs. Notes are nick-only until a live services account is seen.\n\n## People\n\n")

	for _, name := range names {
		if err := v.writePersonLocked(name); err != nil {
			return err
		}
		fmt.Fprintf(&index, "- [[people/%s]]\n", name)
	}
	if err := os.WriteFile(filepath.Join(v.root, "index.md"), []byte(index.String()), 0o640); err != nil {
		return err
	}

	manifest := ingestManifest{Lines: v.total, People: len(v.people), Files: sourceFiles}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(v.root, "ingest-manifest.json"), append(raw, '\n'), 0o640)
}

func renderPerson(rec *personRec) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("type: person\n")
	b.WriteString("ai-first: true\n")
	b.WriteString("identity: nick-only\n")
	fmt.Fprintf(&b, "date: %s\n", time.Now().UTC().Format("2006-01-02"))
	b.WriteString("tags:\n  - person\n  - irc\n  - wdma\n")
	b.WriteString("nicks:\n")
	for _, nick := range sortedSet(rec.Nicks) {
		fmt.Fprintf(&b, "  - %q\n", nick)
	}
	b.WriteString("channels:\n")
	for _, channel := range sortedSet(rec.Channels) {
		fmt.Fprintf(&b, "  - %q\n", channel)
	}
	fmt.Fprintf(&b, "first_seen: %q\n", rec.FirstSeen)
	fmt.Fprintf(&b, "last_seen: %q\n", rec.LastSeen)
	total := 0
	for _, n := range rec.Messages {
		total += n
	}
	fmt.Fprintf(&b, "message_count: %d\n", total)
	b.WriteString("---\n\n")
	var obs strings.Builder
	if len(rec.Hostmasks) == 0 && total == 0 && len(rec.NickChanges) == 0 {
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
	b.WriteString("## For future agent\n\n")
	b.WriteString(agentBrief)
	b.WriteString("## Knowledge\n\n")
	b.WriteString(nothingDurable)
	b.WriteString("\n## Inferences\n\n")
	b.WriteString(noInferences)
	b.WriteString("\n## Observations\n\n")
	b.WriteString(obs.String())

	return b.String()
}

func sortedSet(in map[string]struct{}) []string {
	out := make([]string, 0, len(in))
	for key := range in {
		if key != "" {
			out = append(out, key)
		}
	}
	sort.Strings(out)

	return out
}

var rawLineCounts = struct {
	sync.Mutex
	counts map[string]int
}{counts: map[string]int{}}

func citationExists(root, citation string) error {
	pathPart, lineNo, ok := strings.Cut(citation, ":")
	if !ok {
		return fmt.Errorf("bad citation %q", citation)
	}
	var n int
	if _, err := fmt.Sscan(lineNo, &n); err != nil || n < 1 {
		return fmt.Errorf("bad citation line %q", citation)
	}
	full := filepath.Join(root, filepath.FromSlash(pathPart))
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("citation leaves vault")
	}
	rawLineCounts.Lock()
	defer rawLineCounts.Unlock()
	count, ok := rawLineCounts.counts[full]
	if !ok {
		f, err := os.Open(full)
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		count = 0
		for sc.Scan() {
			count++
		}
		closeErr := f.Close()
		if err := sc.Err(); err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		rawLineCounts.counts[full] = count
	}
	if n > count {
		return fmt.Errorf("citation %s has %d lines", citation, count)
	}

	return nil
}
