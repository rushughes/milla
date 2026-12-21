package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var vaultLogStamp = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\t`)

type vaultSpoken struct {
	Time time.Time
	Nick string
	Text string
}

type backfillOpen struct {
	Nick    string
	Place   string
	Time    time.Time
	Lines   []string
	Private bool
}

func backfillJournal(root, bot, gameBot, gameChannel string) (int, error) {
	bot = strings.TrimSpace(bot)
	if root == "" || bot == "" {
		return 0, fmt.Errorf("vault and nick are required")
	}
	existing := readJournal(root, 0)
	kept := make([]triggerRecord, 0, len(existing))
	seen := map[string]bool{}
	for _, record := range existing {
		if record.Kind == "channel" && record.Outcome == "ignored" {
			continue
		}
		kept = append(kept, record)
		seen[journalKey(record)] = true
	}
	built, err := reconstructJournal(root, bot, gameBot, gameChannel)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, record := range built {
		if seen[journalKey(record)] || journalDuplicate(kept, record) {
			continue
		}
		kept = append(kept, record)
		seen[journalKey(record)] = true
		added++
	}
	if err := writeJournalFiles(root, kept); err != nil {
		return 0, err
	}

	return added, nil
}

func journalDuplicate(existing []triggerRecord, record triggerRecord) bool {
	want, err := time.Parse(time.RFC3339, record.Time)
	if err != nil {
		return false
	}
	for _, have := range existing {
		if !strings.EqualFold(have.Nick, record.Nick) || have.Place != record.Place {
			continue
		}
		haveTrigger := strings.TrimSpace(have.Trigger)
		wantTrigger := strings.TrimSpace(record.Trigger)
		if haveTrigger != wantTrigger && !strings.Contains(haveTrigger, wantTrigger) && !strings.Contains(wantTrigger, haveTrigger) {
			continue
		}
		got, err := time.Parse(time.RFC3339, have.Time)
		if err != nil {
			continue
		}
		delta := want.Sub(got)
		if delta < 0 {
			delta = -delta
		}
		if delta <= 2*time.Minute {
			return true
		}
	}

	return false
}

func reconstructJournal(root, bot, gameBot, gameChannel string) ([]triggerRecord, error) {
	logs := filepath.Join(root, "logs")
	entries, err := os.ReadDir(logs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}

		return nil, err
	}
	gameSlug := channelSlug(gameChannel)
	var records []triggerRecord
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		slug := entry.Name()
		if gameSlug != "" && slug == gameSlug {
			continue
		}
		place := journalPlaceFromSlug(slug)
		files, err := filepath.Glob(filepath.Join(logs, slug, "*.md"))
		if err != nil {
			return nil, err
		}
		for _, path := range files {
			lines, err := readVaultSpoken(path)
			if err != nil {
				return nil, err
			}
			records = append(records, reconstructPlace(lines, place, bot, gameBot)...)
		}
	}

	return records, nil
}

func journalPlaceFromSlug(slug string) string {
	if slug == "dm" || strings.HasPrefix(slug, "dm-") {
		return slug
	}

	return "#" + slug
}

func readVaultSpoken(path string) ([]vaultSpoken, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []vaultSpoken
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scan.Scan() {
		raw := scan.Text()
		if vaultLogStamp.MatchString(raw) {
			parts := strings.SplitN(raw, "\t", 3)
			if len(parts) < 3 {
				continue
			}
			when, err := time.ParseInLocation("2006-01-02 15:04:05", parts[0], time.UTC)
			if err != nil {
				continue
			}
			lines = append(lines, vaultSpoken{Time: when, Nick: parts[1], Text: parts[2]})
			continue
		}
		if len(lines) == 0 {
			continue
		}
		lines[len(lines)-1].Text += "\n" + raw
	}

	return lines, scan.Err()
}

func reconstructPlace(lines []vaultSpoken, place, bot, gameBot string) []triggerRecord {
	private := privatePlace(place)
	open := map[string]*backfillOpen{}
	var lastSpeaker string
	var records []triggerRecord
	flush := func(item *backfillOpen, response string) {
		if item == nil || len(item.Lines) == 0 {
			return
		}
		outcome := "idle"
		if strings.TrimSpace(response) != "" {
			outcome = "replied"
		}
		recordPlace := item.Place
		if recordPlace == "dm" {
			recordPlace = dmPlace(item.Nick)
		}
		records = append(records, triggerRecord{
			Time:     item.Time.UTC().Format(time.RFC3339),
			Kind:     journalKind(recordPlace),
			Place:    recordPlace,
			Nick:     item.Nick,
			Trigger:  logCap(strings.Join(item.Lines, "\n")),
			Response: logCap(strings.TrimSpace(response)),
			Outcome:  outcome,
		})
	}
	i := 0
	for i < len(lines) {
		line := lines[i]
		nick := strings.TrimSpace(line.Nick)
		text := strings.TrimSpace(line.Text)
		if nick == "" || text == "" {
			i++
			continue
		}
		if gameBot != "" && strings.EqualFold(nick, gameBot) {
			i++
			continue
		}
		if operatorMsgBody(bot, text) {
			i++
			continue
		}
		if strings.EqualFold(nick, bot) {
			response, next := collectBotReply(lines, i, bot)
			target := replyTarget(response, lastSpeaker, open)
			if item := open[strings.ToLower(target)]; item != nil {
				flush(item, response)
				delete(open, strings.ToLower(target))
			}
			i = next
			continue
		}
		key := strings.ToLower(nick)
		if private {
			item := open[key]
			if item == nil {
				item = &backfillOpen{Nick: nick, Place: place, Time: line.Time, Private: true}
				open[key] = item
			}
			item.Lines = append(item.Lines, text)
			lastSpeaker = nick
			i++
			continue
		}
		if mentionsNick(text, bot) {
			if item := open[key]; item != nil {
				flush(item, "")
			}
			open[key] = &backfillOpen{Nick: nick, Place: place, Time: line.Time, Lines: []string{text}}
			lastSpeaker = nick
			i++
			continue
		}
		if item := open[key]; item != nil {
			item.Lines = append(item.Lines, text)
			lastSpeaker = nick
		}
		i++
	}
	for _, item := range open {
		flush(item, "")
	}

	return records
}

func collectBotReply(lines []vaultSpoken, start int, bot string) (string, int) {
	var parts []string
	i := start
	for i < len(lines) && strings.EqualFold(strings.TrimSpace(lines[i].Nick), bot) {
		text := strings.TrimSpace(lines[i].Text)
		if text != "" {
			parts = append(parts, text)
		}
		i++
	}

	return strings.Join(parts, "\n"), i
}

func replyTarget(response, lastSpeaker string, open map[string]*backfillOpen) string {
	response = strings.TrimSpace(response)
	for key, item := range open {
		if item == nil {
			continue
		}
		nick := item.Nick
		if strings.HasPrefix(strings.ToLower(response), strings.ToLower(nick)+",") || strings.HasPrefix(strings.ToLower(response), strings.ToLower(nick)+":") {
			return nick
		}
		_ = key
	}
	if lastSpeaker != "" {
		return lastSpeaker
	}

	return ""
}

func operatorMsgBody(bot, text string) bool {
	line := strings.TrimSpace(text)
	if bot != "" {
		line = stripNickPrefix(bot, line)
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false
	}
	word, _ := commandWord(fields[0])

	return word == "msg"
}
