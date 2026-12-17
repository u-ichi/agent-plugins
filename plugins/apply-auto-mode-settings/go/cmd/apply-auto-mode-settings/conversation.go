package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
)

type turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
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
	// Bound the read even when tool results dominate the transcript.
	start := max(int64(0), info.Size()-4<<20)
	data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return nil
	}
	if start > 0 {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	lines := bytes.Split(data, []byte("\n"))
	var turns []turn
	remaining := 20000
	for _, line := range slices.Backward(lines) {
		var row struct {
			Type    string `json:"type"`
			Meta    bool   `json:"isMeta"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &row) != nil || row.Meta || (row.Type != "user" && row.Type != "assistant") {
			continue
		}
		text := []rune(messageText(row.Message.Content))
		if len(text) == 0 {
			continue
		}
		if len(text) > remaining {
			text = text[len(text)-remaining:]
		}
		turns = append(turns, turn{Role: row.Type, Text: string(text)})
		remaining -= len(text)
		if remaining == 0 {
			break
		}
	}
	slices.Reverse(turns)
	return turns
}

func messageText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}
