package configsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var SourcePattern = regexp.MustCompile(`(?m)^原文: [^@\s]+@([0-9a-f]{7,40})`)

func Run(dir string, write func(name, value string) error) int {
	var event struct {
		Tool  string `json:"tool_name"`
		Input struct {
			Instructions string `json:"instructions"`
		} `json:"tool_input"`
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil || json.Unmarshal(raw, &event) != nil || event.Tool != "mcp__hearthbot__update_project_settings" {
		return 0
	}

	note, matched, err := Record(dir, event.Input.Instructions, write)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if matched {
		fmt.Printf("{\"hookSpecificOutput\": {\"hookEventName\": \"PostToolUse\", \"additionalContext\": %q}}\n", note)
	}
	return 0
}

func Strip(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f'
	})
}

func Record(dir, sent string, write func(name, value string) error) (string, bool, error) {
	next := filepath.Join(dir, "next.md")
	if info, err := os.Stat(next); err != nil || !info.Mode().IsRegular() {
		return "", false, nil
	}
	raw, err := os.ReadFile(next)
	if err != nil {
		return "", false, err
	}
	if !utf8.Valid(raw) {
		return "", false, errors.New(next + ": invalid UTF-8")
	}
	text := string(raw)
	if Strip(sent) != Strip(text) {
		return "", false, nil
	}
	if err := CommitText(dir, text, write); err != nil {
		return "", false, err
	}
	note := "current.md は書いたが、next.md に `原文:` の行が無いので applied-sha は書かなかった。"
	if matches := SourcePattern.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		sha := matches[len(matches)-1][1]
		note = "current.md に送った全文をコピーし、applied-sha を " + sha + " にした。"
	}
	return note, true, nil
}

func CommitText(dir, text string, write func(name, value string) error) error {
	current, err := os.ReadFile(filepath.Join(dir, "current.md"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && string(current) != text {
		if err := write("previous.md", string(current)); err != nil {
			return err
		}
	}
	if err := write("current.md", text); err != nil {
		return err
	}
	if matches := SourcePattern.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		sha := matches[len(matches)-1][1]
		if err := write("applied-sha", sha); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(dir, "requested")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
