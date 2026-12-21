package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lrstanley/girc"
)

const journalKeep = 200

type triggerRecord struct {
	Time     string `json:"time"`
	Kind     string `json:"kind"`
	Place    string `json:"place"`
	Nick     string `json:"nick"`
	Host     string `json:"host"`
	Account  string `json:"account"`
	Trigger  string `json:"trigger"`
	Response string `json:"response,omitempty"`
	Outcome  string `json:"outcome"`
}

var journalMu sync.Mutex

func journalDir(root string) string {
	return filepath.Join(root, "triggers")
}

func journalPath(root string, day time.Time) string {
	return filepath.Join(journalDir(root), day.UTC().Format("2006-01-02")+".jsonl")
}

func journalKind(place string) string {
	if privatePlace(place) {
		return "pm"
	}

	return "channel"
}

func journalEvent(vault *Vault, cfg *TomlConfig, event girc.Event, place, trigger, response, outcome string) {
	if vault == nil || vault.Root() == "" {
		return
	}
	nick := ""
	if event.Source != nil {
		nick = event.Source.Name
	}
	record := triggerRecord{
		Time:     time.Now().UTC().Format(time.RFC3339),
		Kind:     journalKind(place),
		Place:    place,
		Nick:     nick,
		Host:     hostmask(event),
		Account:  accountFromEvent(event),
		Trigger:  logCap(strings.TrimSpace(trigger)),
		Response: logCap(strings.TrimSpace(response)),
		Outcome:  outcome,
	}
	if cfg != nil && cfg.IrcNick != "" && strings.EqualFold(nick, cfg.IrcNick) {
		return
	}
	if err := appendJournal(vault.Root(), record); err != nil {
		errorf("%v", err)
	}
}

func appendJournal(root string, record triggerRecord) error {
	if root == "" {
		return nil
	}
	journalMu.Lock()
	defer journalMu.Unlock()
	if err := os.MkdirAll(journalDir(root), 0o750); err != nil {
		return err
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	path := journalPath(root, time.Now())
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(payload)

	return err
}

func readJournal(root string, limit int) []triggerRecord {
	if root == "" {
		return nil
	}
	if limit <= 0 {
		limit = journalKeep
	}
	var records []triggerRecord
	now := time.Now().UTC()
	for _, day := range []time.Time{now, now.Add(-24 * time.Hour)} {
		records = append(readJournalFile(journalPath(root, day)), records...)
	}
	if len(records) > limit {
		records = records[len(records)-limit:]
	}
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}

	return records
}

func readJournalFile(path string) []triggerRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var records []triggerRecord
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		var record triggerRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		records = append(records, record)
	}

	return records
}

func journalCounts(records []triggerRecord) (total, pms, replied int, last string) {
	today := time.Now().UTC().Format("2006-01-02")
	for _, record := range records {
		if !strings.HasPrefix(record.Time, today) {
			continue
		}
		total++
		if record.Kind == "pm" {
			pms++
		}
		if record.Outcome == "replied" {
			replied++
		}
		if last == "" || record.Time > last {
			last = record.Time
		}
	}

	return total, pms, replied, last
}
