package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

type celebrity struct {
	Canonical string
	Aliases   []string
}

type celebrityMention struct {
	Canonical string
	Alias     string
	Nick      string
	Source    string
	Quote     string
	Liking    bool
	Line      int
}

// celebrityCatalog is the spelling authority. Aliases are matched as typed,
// including misspellings. Bare "scarlet" is not an alias: in these logs it is
// a cat, a novel, and a jam.
var celebrityCatalog = []celebrity{
	{
		Canonical: "Scarlett Johansson",
		Aliases: []string{
			"scarlett johansson",
			"scarlett johanson",
			"scarlett johannson",
			"scarlett johannsen",
			"scarlett johansen",
			"scarlet johansson",
			"scarlet johanson",
			"scarlettjohansson",
		},
	},
	{
		Canonical: "Ana de Armas",
		Aliases:   []string{"ana de armas"},
	},
}

func celebrityMentions(rel string, lines []string) []celebrityMention {
	var out []celebrityMention
	for i, line := range lines {
		for _, found := range matchCelebrities(line) {
			out = append(out, celebrityMention{
				Canonical: found.canonical,
				Alias:     found.alias,
				Nick:      lineSpeaker(line),
				Source:    fmt.Sprintf("%s:%d", rel, i+1),
				Quote:     lineQuote(line),
				Line:      i,
			})
		}
	}
	markApproval(lines, out)

	return out
}

type celebrityHit struct {
	canonical string
	alias     string
	at        int
}

func matchCelebrities(line string) []celebrityHit {
	hay := strings.ToLower(line)
	var hits []celebrityHit
	for _, person := range celebrityCatalog {
		for _, alias := range person.Aliases {
			at := strings.Index(hay, alias)
			if at < 0 {
				continue
			}
			hits = append(hits, celebrityHit{canonical: person.Canonical, alias: alias, at: at})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].at != hits[j].at {
			return hits[i].at < hits[j].at
		}

		return len(hits[i].alias) > len(hits[j].alias)
	})
	var kept []celebrityHit
	coveredUntil := -1
	seen := map[string]bool{}
	for _, hit := range hits {
		if seen[hit.canonical] || hit.at < coveredUntil {
			continue
		}
		seen[hit.canonical] = true
		kept = append(kept, hit)
		if end := hit.at + len(hit.alias); end > coveredUntil {
			coveredUntil = end
		}
	}

	return kept
}

func lineSpeaker(line string) string {
	parts := strings.Split(line, "\t")
	if len(parts) < 3 {
		return ""
	}
	prefix := strings.TrimSpace(parts[1])
	if prefix == "*" {
		fields := strings.Fields(parts[2])
		if len(fields) == 0 {
			return ""
		}

		return stripModePrefix(fields[0])
	}

	return stripModePrefix(prefix)
}

func lineQuote(line string) string {
	parts := strings.Split(line, "\t")
	if len(parts) < 3 {
		return strings.TrimSpace(line)
	}
	quote := strings.TrimSpace(parts[len(parts)-1])
	quote = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}

		return r
	}, quote)
	if len(quote) > 180 {
		quote = quote[:180] + "..."
	}

	return quote
}

func markApproval(lines []string, mentions []celebrityMention) {
	for i := range mentions {
		if !approvingLine(lines[mentions[i].Line], mentions[i].Alias) {
			continue
		}
		speaker := mentions[i].Nick
		for j := mentions[i].Line + 1; j < len(lines) && j <= mentions[i].Line+3; j++ {
			if lineSpeaker(lines[j]) != speaker {
				continue
			}
			if strings.Contains(strings.ToLower(lines[j]), "definitely also") {
				mentions[i].Liking = true
				break
			}
		}
	}
}

func approvingLine(line, alias string) bool {
	low := strings.ToLower(line)

	return strings.Contains(low, "probably "+alias) || strings.Contains(low, "maybe also "+alias)
}

func indexCelebrities(root string) (int, error) {
	var mentions []celebrityMention
	for _, rel := range rawLogFiles(root) {
		lines, err := readVaultLog(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return 0, err
		}
		mentions = append(mentions, celebrityMentions(rel, lines)...)
	}
	if err := writeCelebrityReference(root, mentions); err != nil {
		return 0, err
	}

	return len(mentions), nil
}

func writeCelebrityReference(root string, mentions []celebrityMention) error {
	dir := filepath.Join(root, "references")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("---\ntype: reference\nai-first: true\n---\n\n")
	b.WriteString("# Celebrities\n\n")
	b.WriteString("Headings are the usual spelling. Quotes keep the spelling that was typed.\n\n")
	byName := map[string][]celebrityMention{}
	var names []string
	for _, mention := range mentions {
		if _, ok := byName[mention.Canonical]; !ok {
			names = append(names, mention.Canonical)
		}
		byName[mention.Canonical] = append(byName[mention.Canonical], mention)
	}
	sort.Strings(names)
	if len(names) == 0 {
		b.WriteString("No catalogued names have been mentioned.\n")
	}
	for _, name := range names {
		list := byName[name]
		fmt.Fprintf(&b, "## %s\n\n", name)
		aliases := map[string]struct{}{}
		var likers []celebrityMention
		for _, mention := range list {
			aliases[mention.Alias] = struct{}{}
			if mention.Liking {
				likers = append(likers, mention)
			}
		}
		seen := make([]string, 0, len(aliases))
		for alias := range aliases {
			seen = append(seen, alias)
		}
		sort.Strings(seen)
		fmt.Fprintf(&b, "Typed as: %s\n\n", strings.Join(seen, ", "))
		if len(likers) > 0 {
			who := map[string]struct{}{}
			for _, mention := range likers {
				who[mention.Nick] = struct{}{}
			}
			nicks := make([]string, 0, len(who))
			for nick := range who {
				nicks = append(nicks, nick)
			}
			sort.Strings(nicks)
			for _, nick := range nicks {
				fmt.Fprintf(&b, "%s likes %s. The line names her as someone he would make an exception for, and he then said he definitely would. The log spelling is kept in the quote.\n\n", nick, name)
			}
		}
		b.WriteString("### Mentions\n\n")
		for _, mention := range list {
			fmt.Fprintf(&b, "- %s, %s: `%s`\n", mention.Nick, mention.Source, mention.Quote)
		}
		b.WriteString("\n")
	}

	return os.WriteFile(filepath.Join(dir, "celebrities.md"), []byte(b.String()), 0o640)
}
