package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type sinceCursor struct {
	Since string         `json:"since"`
	Line  map[string]int `json:"line"`
	Done  bool           `json:"done"`
}

func sincePath(root string) string {
	return filepath.Join(root, "luna-since.json")
}

func readSince(root string) (sinceCursor, error) {
	raw, err := os.ReadFile(sincePath(root))
	if err != nil {
		return sinceCursor{}, err
	}
	var cur sinceCursor
	err = json.Unmarshal(raw, &cur)

	return cur, err
}

func writeSince(root string, cur sinceCursor) error {
	if cur.Line == nil {
		cur.Line = map[string]int{}
	}
	raw, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}

	return writeAtomic(sincePath(root), append(raw, '\n'), 0o640)
}

func logDay(rel string) string {
	return strings.TrimSuffix(filepath.Base(rel), ".md")
}

func historicPeopleDone(root string) error {
	cp, err := readCheckpoint(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}

		return err
	}
	if !cp.Done {
		return fmt.Errorf("historic enrich is not finished")
	}

	return nil
}

func enrichSince(ctx context.Context, root, since string, opt enrichOptions, chat ChatFunc) error {
	if since == "" {
		return fmt.Errorf("since day is required")
	}
	if err := historicPeopleDone(root); err != nil {
		return err
	}
	if opt.Window <= 0 {
		opt.Window = 32768
	}
	if opt.Overlap <= 0 || opt.Overlap >= 1 {
		opt.Overlap = 0.15
	}
	cur, err := readSince(root)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if cur.Since == "" {
		cur.Since = since
	}
	if cur.Line == nil {
		cur.Line = map[string]int{}
	}
	marks, err := readCatchupMarks(root)
	if err != nil {
		return err
	}
	today := time.Now().UTC().Format("2006-01-02")
	files := sinceFiles(root, cur.Since, today, marks)
	for _, rel := range files {
		if _, ok := cur.Line[rel]; ok {
			continue
		}
		start := 0
		if mark, ok := marks[rel]; ok && mark.Before > 0 {
			start = mark.Before
		}
		cur.Line[rel] = start
	}
	overlap := int(float64(opt.Window) * opt.Overlap)
	if overlap < 0 || overlap >= opt.Window {
		overlap = 0
	}
	windows := 0
	for _, rel := range files {
		lines, err := readVaultLog(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if cur.Line[rel] > len(lines) {
			cur.Line[rel] = len(lines)
		}
		if cur.Line[rel] >= len(lines) {
			continue
		}
		spans, err := windowsFromCosts(lineCosts(lines, opt.Ratio), opt.Window, overlap)
		if err != nil {
			return err
		}
		for _, span := range spans {
			if span.To <= cur.Line[rel] {
				continue
			}
			kept, err := enrichSpan(ctx, root, rel, lines, span, chat)
			if err != nil {
				return err
			}
			cur.Line[rel] = span.To
			cur.Done = false
			if err := writeSince(root, cur); err != nil {
				return err
			}
			windows++
			log.Printf("since %s lines %d-%d kept %d", rel, span.From+1, span.To, kept)
			if opt.MaxWindows > 0 && windows >= opt.MaxWindows {
				return nil
			}
		}
		cur.Line[rel] = len(lines)
		if err := writeSince(root, cur); err != nil {
			return err
		}
	}
	cur.Done = true
	log.Print("since finished")

	return writeSince(root, cur)
}

func sinceFiles(root, since, today string, marks map[string]catchupFile) []string {
	var out []string
	for _, rel := range rawLogFiles(root) {
		day := logDay(rel)
		if day == "" || day >= today {
			continue
		}
		mark, ok := marks[rel]
		grown := ok && mark.After > mark.Before
		if day >= since || grown {
			out = append(out, rel)
		}
	}

	return out
}
