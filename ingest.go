package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func ingestWeechat(vaultRoot string, logs []string) (ingestManifest, error) {
	if err := os.RemoveAll(filepath.Join(vaultRoot, "logs")); err != nil {
		return ingestManifest{}, err
	}
	if err := os.RemoveAll(filepath.Join(vaultRoot, "people")); err != nil {
		return ingestManifest{}, err
	}
	vault, err := OpenVault(vaultRoot)
	if err != nil {
		return ingestManifest{}, err
	}
	defer vault.Close()
	vault.SetBatch(true)

	var files []fileManifest
	for _, path := range logs {
		channel := channelFromWeechatName(path)
		f, err := os.Open(path)
		if err != nil {
			return ingestManifest{}, err
		}
		n, err := readWeechat(f, func(line weechatLine) error {
			return vault.record(channel, line)
		})
		f.Close()
		if err != nil {
			return ingestManifest{}, fmt.Errorf("%s: %w", path, err)
		}
		files = append(files, fileManifest{Name: filepath.Base(path), Lines: n})
	}
	if err := vault.FlushPeople(files); err != nil {
		return ingestManifest{}, err
	}
	manifest := ingestManifest{Lines: vault.total, People: len(vault.people), Files: files}
	if err := writeCheckpoint(vaultRoot, lunaCheckpoint{
		Window:  8192,
		Overlap: 0.15,
		Files:   rawLogFiles(vaultRoot),
		Line:    0,
		Done:    false,
	}); err != nil {
		return manifest, err
	}

	return manifest, nil
}

func rawLogFiles(root string) []string {
	var files []string
	_ = filepath.Walk(filepath.Join(root, "logs"), func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".md") {
			rel, relErr := filepath.Rel(root, path)
			if relErr == nil {
				files = append(files, filepath.ToSlash(rel))
			}
		}

		return nil
	})
	sort.Strings(files)

	return files
}

func reviewVault(vaultRoot string, logs []string) error {
	manifestPath := filepath.Join(vaultRoot, "ingest-manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	var manifest ingestManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}

	sourceLines := 0
	for _, path := range logs {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		n, err := readWeechat(f, func(weechatLine) error { return nil })
		f.Close()
		if err != nil {
			return err
		}
		sourceLines += n
		if err := compareSourceFile(vaultRoot, path); err != nil {
			return err
		}
	}
	if sourceLines != manifest.Lines {
		return fmt.Errorf("manifest lines %d != source lines %d", manifest.Lines, sourceLines)
	}

	vaultLines, err := countRawLines(vaultRoot)
	if err != nil {
		return err
	}
	if vaultLines != sourceLines {
		return fmt.Errorf("vault lines %d != source lines %d", vaultLines, sourceLines)
	}

	people, err := filepath.Glob(filepath.Join(vaultRoot, "people", "*.md"))
	if err != nil {
		return err
	}
	if len(people) != manifest.People {
		return fmt.Errorf("people files %d != manifest %d", len(people), manifest.People)
	}
	for _, path := range people {
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(body)
		for _, need := range []string{"type: person", "ai-first: true", "identity: nick-only", "## For future agent", "## Observations", "## Inferences"} {
			if !strings.Contains(text, need) {
				return fmt.Errorf("%s missing %s", path, need)
			}
		}
		if err := checkCitations(vaultRoot, text); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}

	return nil
}

func compareSourceFile(vaultRoot, source string) error {
	channel := channelFromWeechatName(source)
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	sourceScan := bufio.NewScanner(f)
	sourceScan.Buffer(make([]byte, 64*1024), 1024*1024)

	dir := filepath.Join(vaultRoot, "logs", channelSlug(channel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var vaultScanners []*bufio.Scanner
	var open []*os.File
	defer func() {
		for _, f := range open {
			f.Close()
		}
	}()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		vf, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			return err
		}
		open = append(open, vf)
		sc := bufio.NewScanner(vf)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		vaultScanners = append(vaultScanners, sc)
	}
	si := 0
	n := 0
	for sourceScan.Scan() {
		n++
		for si < len(vaultScanners) && !vaultScanners[si].Scan() {
			if err := vaultScanners[si].Err(); err != nil {
				return err
			}
			si++
		}
		if si >= len(vaultScanners) {
			return fmt.Errorf("%s vault ended at source line %d", channel, n)
		}
		if vaultScanners[si].Text() != sourceScan.Text() {
			return fmt.Errorf("%s line %d drifted", channel, n)
		}
	}
	if err := sourceScan.Err(); err != nil {
		return err
	}
	for si < len(vaultScanners) {
		if vaultScanners[si].Scan() {
			return fmt.Errorf("%s vault has extra lines", channel)
		}
		if err := vaultScanners[si].Err(); err != nil {
			return err
		}
		si++
	}

	return nil
}

func countRawLines(root string) (int, error) {
	n := 0
	err := filepath.Walk(filepath.Join(root, "logs"), func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			n++
		}

		return sc.Err()
	})

	return n, err
}

func checkCitations(root, body string) error {
	for _, field := range []string{"first ", "last "} {
		_ = field
	}
	rest := body
	for {
		i := strings.Index(rest, "logs/")
		if i < 0 {
			return nil
		}
		rest = rest[i:]
		end := strings.IndexAny(rest, " )\n")
		if end < 0 {
			end = len(rest)
		}
		citation := strings.TrimRight(rest[:end], ".,")
		if strings.Contains(citation, ":") {
			if err := citationExists(root, citation); err != nil {
				return err
			}
		}
		if len(rest) <= end {
			return nil
		}
		rest = rest[end:]
	}
}
