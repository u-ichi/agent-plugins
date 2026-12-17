package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type transcriptRow struct {
	Type       string `json:"type"`
	Meta       bool   `json:"isMeta"`
	Sidechain  bool   `json:"isSidechain"`
	Compact    bool   `json:"isCompactSummary"`
	Summary    string `json:"summary"`
	SourceTool string `json:"sourceToolAssistantUUID"`
	Origin     struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func conversation(path string) []turn {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	limit, err := strconv.Atoi(os.Getenv(prefix + "TRANSCRIPT_CHARS"))
	if err != nil || limit <= 0 {
		limit = 150000
	}
	reader := bufio.NewReader(f)
	var turns []turn
	var summary string
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil
		}
		if len(line) == 0 {
			break
		}
		var row transcriptRow
		if json.Unmarshal(line, &row) != nil || row.Sidechain {
			continue
		}
		if row.Compact || row.Type == "summary" {
			text := messageText(row.Message.Content, false)
			if text == "" {
				text = row.Summary
			}
			if text != "" {
				summary = text
			}
			continue
		}
		if row.Meta || (row.Type != "user" && row.Type != "assistant") {
			continue
		}
		if row.Type == "user" && (row.SourceTool != "" || (row.Origin.Kind != "" && row.Origin.Kind != "human")) {
			continue
		}
		if text := messageText(row.Message.Content, row.Type == "assistant"); text != "" {
			turns = append(turns, turn{Role: row.Type, Text: text})
		}
	}
	return selectTurns(turns, summary, limit)
}

func selectTurns(turns []turn, summary string, remaining int) []turn {
	// Never truncate a user's request into a different instruction.
	overflow := false
	for i, t := range slices.Backward(turns) {
		if t.Role != "user" {
			continue
		}
		size := utf8.RuneCountInString(t.Text)
		if overflow || size > remaining {
			overflow = true
			turns[i] = turn{}
			continue
		}
		remaining -= size
	}
	if utf8.RuneCountInString(summary) > remaining {
		summary = string([]rune(summary)[:remaining])
	}
	remaining -= utf8.RuneCountInString(summary)
	for i, t := range slices.Backward(turns) {
		if t.Role != "assistant" {
			continue
		}
		if remaining == 0 {
			turns[i] = turn{}
			continue
		}
		size := utf8.RuneCountInString(t.Text)
		if size > remaining {
			turns[i].Text = string([]rune(t.Text)[size-remaining:])
		}
		remaining -= min(remaining, size)
	}
	turns = slices.DeleteFunc(turns, func(t turn) bool { return t.Text == "" })
	if summary != "" {
		turns = slices.Insert(turns, 0, turn{Role: "summary", Text: summary})
	}
	return turns
}

func messageText(content json.RawMessage, assistant bool) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Name string `json:"name"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		switch block.Type {
		case "text":
			parts = append(parts, block.Text)
		case "tool_use":
			if assistant && block.Name != "" {
				parts = append(parts, "tool: "+block.Name)
			}
		}
	}
	return strings.Join(parts, "\n")
}
