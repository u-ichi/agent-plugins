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
	SourceTool string `json:"sourceToolAssistantUUID"`
	Origin     struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func conversation(path, toolID string) []turn {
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
		limit = 4000
	}
	reader := bufio.NewReader(f)
	var users []turn
	var assistant string
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil
		}
		if len(line) == 0 {
			break
		}
		var row transcriptRow
		if json.Unmarshal(line, &row) != nil || row.Sidechain || row.Meta || row.Compact {
			continue
		}
		switch row.Type {
		case "user":
			if row.SourceTool != "" || (row.Origin.Kind != "" && row.Origin.Kind != "human") {
				continue
			}
			text, _ := row.text("")
			if text != "" {
				users = append(users, turn{Role: "user", Text: text})
			}
		case "assistant":
			text, found := row.text(toolID)
			if text != "" {
				assistant = text
			}
			if found {
				return recentTurns(users, assistant, limit)
			}
		}
	}
	return recentTurns(users, assistant, limit)
}

func recentTurns(users []turn, assistant string, limit int) []turn {
	for i, t := range slices.Backward(users) {
		size := utf8.RuneCountInString(t.Text)
		if size >= limit {
			users = users[i:]
			users[0].Text = string([]rune(t.Text)[size-limit:])
			break
		}
		limit -= size
	}
	if assistant != "" {
		if n := utf8.RuneCountInString(assistant); n > 1000 {
			assistant = string([]rune(assistant)[n-1000:])
		}
		users = append(users, turn{Role: "assistant", Text: assistant})
	}
	return users
}

func (r transcriptRow) text(toolID string) (string, bool) {
	var text string
	if json.Unmarshal(r.Message.Content, &text) == nil {
		return text, false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		return "", false
	}
	var parts []string
	for _, block := range blocks {
		if block.Type == "tool_use" && toolID != "" && block.ID == toolID {
			return text, true
		}
		if block.Type != "text" || block.Text == "" {
			continue
		}
		if r.Type == "assistant" {
			text = block.Text
		} else {
			parts = append(parts, block.Text)
		}
	}
	if r.Type == "assistant" {
		return text, false
	}
	return strings.Join(parts, "\n"), false
}
