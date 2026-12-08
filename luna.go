package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type lunaCheckpoint struct {
	Window    int      `json:"window"`
	Overlap   float64  `json:"overlap"`
	Files     []string `json:"files"`
	FileIndex int      `json:"fileIndex"`
	Line      int      `json:"line"`
	Done      bool     `json:"done"`
}

type observation struct {
	Nick       string `json:"nick"`
	Claim      string `json:"claim"`
	Confidence string `json:"confidence"`
	Evidence   string `json:"evidence"`
	Source     string `json:"source"`
}

type observationDoc struct {
	Observations []observation `json:"observations"`
}

type ChatFunc func(ctx context.Context, system, user string) (string, error)

func writeCheckpoint(root string, cp lunaCheckpoint) error {
	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(root, "luna-checkpoint.json"), append(raw, '\n'), 0o640)
}

func readCheckpoint(root string) (lunaCheckpoint, error) {
	raw, err := os.ReadFile(filepath.Join(root, "luna-checkpoint.json"))
	if err != nil {
		return lunaCheckpoint{}, err
	}
	var cp lunaCheckpoint
	err = json.Unmarshal(raw, &cp)

	return cp, err
}

func keepObservation(root string, lines []string, span lineSpan, obs observation) bool {
	switch obs.Confidence {
	case "stated", "high", "medium", "speculation":
	default:
		return false
	}
	if obs.Claim == "" || len(obs.Evidence) < 8 || obs.Source == "" || strings.TrimSpace(obs.Nick) == "" {
		return false
	}
	n := sourceLine(obs.Source)
	var line string
	if n >= 1 && n-1 >= span.From && n-1 < span.To && n-1 < len(lines) {
		if err := citationExists(root, obs.Source); err != nil {
			return false
		}
		line = lines[n-1]
	} else {
		cited, err := readCitedLine(root, obs.Source)
		if err != nil {
			return false
		}
		line = cited
	}

	return strings.Contains(line, obs.Evidence) && speakerIs(line, obs.Nick) && claimGrounded(obs.Claim, line, obs.Confidence)
}

func speakerIs(line, nick string) bool {
	nick = stripModePrefix(strings.TrimSpace(nick))
	if nick == "" {
		return false
	}
	parts := strings.Split(line, "\t")
	if len(parts) < 3 {
		return false
	}
	prefix := strings.TrimSpace(parts[1])
	if prefix == "*" {
		fields := strings.Fields(parts[2])

		return len(fields) > 0 && strings.EqualFold(stripModePrefix(fields[0]), nick)
	}

	return strings.EqualFold(stripModePrefix(prefix), nick)
}

func claimGrounded(claim, line, _ string) bool {
	hay := strings.ToLower(line)
	tokens := strings.FieldsFunc(claim, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, token := range tokens {
		if !tokenMustMatchEvidence(token, i == 0) {
			continue
		}
		if strings.Contains(hay, strings.ToLower(token)) {
			continue
		}

		return false
	}

	return true
}

func tokenMustMatchEvidence(token string, first bool) bool {
	if token == "" {
		return false
	}
	if strings.IndexFunc(token, unicode.IsDigit) >= 0 {
		return true
	}
	if first {
		rest := []rune(token)
		for _, r := range rest[1:] {
			if unicode.IsUpper(r) {
				return true
			}
		}

		return false
	}
	r, _ := utf8.DecodeRuneInString(token)

	return unicode.IsUpper(r)
}

func applyObservations(root string, kept []observation) error {
	return storeObservations(root, kept)
}

func lunaComplete(ctx context.Context, cfg *TomlConfig, system, user string) (string, error) {
	return lunaChat(ctx, cfg, system, user, 8192, true, false)
}

var errThinkingTruncated = errors.New("thinking truncated")

func lunaChat(ctx context.Context, cfg *TomlConfig, system, user string, maxTokens int, jsonObject, trace bool) (string, error) {
	text, err := lunaChatOnce(ctx, cfg, system, user, maxTokens, jsonObject, !jsonObject, trace)
	if errors.Is(err, errThinkingTruncated) {
		warnf("luna retry without thinking")

		return lunaChatOnce(ctx, cfg, system, user, maxTokens, jsonObject, false, trace)
	}

	return text, err
}

func lunaChatOnce(ctx context.Context, cfg *TomlConfig, system, user string, maxTokens int, jsonObject, think, trace bool) (string, error) {
	if maxTokens <= 0 {
		maxTokens = 512
	}
	if trace {
		debugf("luna wait")
	}

	return withLunaLock(func() (string, error) {
		return lunaChatLocked(ctx, cfg, system, user, maxTokens, jsonObject, think, trace)
	})
}

func lunaChatLocked(ctx context.Context, cfg *TomlConfig, system, user string, maxTokens int, jsonObject, thinking, trace bool) (string, error) {
	if cfg.Endpoint == "" || cfg.Model == "" {
		return "", fmt.Errorf("luna endpoint and model are required")
	}
	if !jsonObject {
		infof("luna request system=%d user=%d", len(system), len(user))
	}
	if trace {
		debugf("luna system %s", logCap(system))
		debugf("luna user %s", logCap(user))
	}
	temperature := 0.0
	if thinking {
		temperature = 0.6
	}
	request := map[string]any{
		"model":       cfg.Model,
		"temperature": temperature,
		"max_tokens":  maxTokens,
		"chat_template_kwargs": map[string]any{
			"enable_thinking": thinking,
		},
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
	}
	if jsonObject {
		request["response_format"] = map[string]string{"type": "json_object"}
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.Endpoint, "/")+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Apikey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Apikey)
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		errorf("luna response error after %s: %v", time.Since(started).Round(time.Millisecond), err)

		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		errorf("luna response error after %s: %v", time.Since(started).Round(time.Millisecond), err)

		return "", err
	}
	if resp.StatusCode >= 300 {
		snippet := string(body)
		if len(snippet) > 400 {
			snippet = snippet[:400]
		}
		errorf("luna status %d: %s", resp.StatusCode, snippet)

		return "", fmt.Errorf("luna status %d: %s", resp.StatusCode, snippet)
	}
	var decoded struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Content   string `json:"content"`
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		errorf("luna response error after %s: %v", time.Since(started).Round(time.Millisecond), err)

		return "", err
	}
	if len(decoded.Choices) == 0 {
		err := fmt.Errorf("empty luna response")
		errorf("luna response error after %s: %v", time.Since(started).Round(time.Millisecond), err)

		return "", err
	}
	content := stripThink(decoded.Choices[0].Message.Content)
	if strings.TrimSpace(content) == "" && thinking && decoded.Choices[0].Finish == "length" {
		return "", errThinkingTruncated
	}
	if strings.TrimSpace(content) == "" && !thinking {
		content = stripThink(decoded.Choices[0].Message.Reasoning)
	}
	if !jsonObject {
		infof("luna response status=%d %s finish=%s content=%d", resp.StatusCode, time.Since(started).Round(time.Millisecond), decoded.Choices[0].Finish, len(strings.TrimSpace(content)))
	}
	if trace {
		debugf("luna response body=%s", logCap(string(body)))
	}

	return content, nil
}

func stripThink(s string) string {
	for {
		i := strings.Index(s, "<think>")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "</think>")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+len("</think>"):]
	}
}

func lunaTokenCount(ctx context.Context, cfg *TomlConfig, text string) (int, error) {
	endpoint := cfg.EndpointTokens
	if endpoint == "" {
		endpoint = strings.TrimSuffix(cfg.Endpoint, "/v1") + "/tokenize"
	}
	payload, err := json.Marshal(map[string]string{"model": cfg.Model, "content": text})
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Apikey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Apikey)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var decoded struct {
		Tokens []int `json:"tokens"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return 0, err
	}
	if len(decoded.Tokens) == 0 {
		return 0, fmt.Errorf("tokenizer returned no tokens")
	}

	return len(decoded.Tokens), nil
}

func runWindows(ctx context.Context, root string, lines []string, costs []int, size, overlap int, citations []string, chat ChatFunc) (int, error) {
	spans, err := windowsFromCosts(costs, size, overlap)
	if err != nil {
		return 0, err
	}
	keptN := 0
	system := factSystemPrompt
	for _, span := range spans {
		var b strings.Builder
		for i := span.From; i < span.To && i < len(lines); i++ {
			source := ""
			if i < len(citations) {
				source = citations[i]
			}
			fmt.Fprintf(&b, "%s %s\n", source, lines[i])
		}
		raw, err := chat(ctx, system, b.String())
		if err != nil {
			return keptN, err
		}
		var doc observationDoc
		if err := json.Unmarshal([]byte(extractJSON(raw)), &doc); err != nil {
			continue
		}
		var kept []observation
		for _, obs := range doc.Observations {
			if keepObservation(root, lines, span, obs) {
				kept = append(kept, obs)
			}
		}
		if err := applyObservations(root, kept); err != nil {
			return keptN, err
		}
		keptN += len(kept)
	}

	return keptN, nil
}

func extractJSON(raw string) string {
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start >= 0 && end > start {
		return raw[start : end+1]
	}

	return raw
}

func chooseWindow(ok map[int]bool, sizes []int) int {
	best := 0
	for _, size := range sizes {
		if ok[size] && size > best {
			best = size
		}
	}
	if best == 0 && len(sizes) > 0 {
		best = sizes[0]
	}

	return best
}
