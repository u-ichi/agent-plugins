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

var source = regexp.MustCompile(`(?m)^原文: u-ichi/claude-projects-config@([0-9a-f]{7,40})`)
var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func Run() int {
	if os.Getenv("CLAUDE_CODE_PROJECTS_SESSION") != "1" {
		return 0
	}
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

	if err := record(event.Input.Instructions); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func strip(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f'
	})
}

func record(sent string) error {
	dir, set := os.LookupEnv("CONFIG_SYNC_DIR")
	if !set {
		dir = "/mnt/project-files/config-sync"
	}
	next := filepath.Join(dir, "next.md")
	if info, err := os.Stat(next); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	raw, err := os.ReadFile(next)
	if err != nil {
		return err
	}
	if !utf8.Valid(raw) {
		return errors.New(next + ": invalid UTF-8")
	}
	text := newlines.Replace(string(raw))
	if strip(sent) != strip(text) {
		return nil
	}
	if err := os.WriteFile(filepath.Join(dir, "current.md"), []byte(text), 0666); err != nil {
		return err
	}
	note := "current.md は書いたが、next.md に `原文:` の行が無いので applied-sha は書かなかった。"
	if match := source.FindStringSubmatch(text); match != nil {
		sha := match[1]
		if err := os.WriteFile(filepath.Join(dir, "applied-sha"), []byte(sha), 0666); err != nil {
			return err
		}
		note = "current.md に送った全文をコピーし、applied-sha を " + sha + " にした。"
	}
	fmt.Printf("{\"hookSpecificOutput\": {\"hookEventName\": \"PostToolUse\", \"additionalContext\": %q}}\n", note)
	return nil
}
