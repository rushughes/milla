package main

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
)

//go:embed SOUL.md
var defaultSoul string

func soulPath(root string) string {
	return filepath.Join(root, "SOUL.md")
}

func loadSoul(root string) string {
	if root == "" {
		return ""
	}
	data, err := os.ReadFile(soulPath(root))
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(data))
}

func ensureSoul(root string) error {
	if root == "" {
		return nil
	}
	path := soulPath(root)
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	return os.WriteFile(path, []byte(defaultSoul), 0o640)
}

func replyPrompt(root, extra string) string {
	parts := make([]string, 0, 3)
	if soul := loadSoul(root); soul != "" {
		parts = append(parts, soul)
	}
	if text := strings.TrimSpace(extra); text != "" {
		parts = append(parts, text)
	}
	parts = append(parts, replySystemPrompt)

	return strings.Join(parts, "\n\n")
}
