package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type settings map[string][]string

var ruleLists = [...]string{"environment", "allow", "soft_deny", "hard_deny"}

func readAutoMode(cwd string) settings {
	path := os.Getenv(prefix + "FILE")
	if path == "" {
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil
			}
			dir = filepath.Join(home, ".claude")
		}
		path = filepath.Join(dir, "settings.json")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || projectSettings(resolved, cwd) || (path != resolved && projectSettings(path, cwd)) {
		return nil
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return nil
	}
	var file struct {
		AutoMode map[string]json.RawMessage `json:"autoMode"`
	}
	if json.Unmarshal(data, &file) != nil {
		return nil
	}
	rules := settings{}
	for _, key := range ruleLists {
		raw, ok := file.AutoMode[key]
		if !ok {
			continue
		}
		var entries []any
		if json.Unmarshal(raw, &entries) != nil || entries == nil {
			return nil
		}
		rules[key] = make([]string, len(entries))
		for i, entry := range entries {
			text, ok := entry.(string)
			if !ok {
				return nil
			}
			rules[key][i] = text
		}
	}
	return rules
}

func projectSettings(path, cwd string) bool {
	dir := filepath.Dir(path)
	match, _ := filepath.Match("settings*.json", filepath.Base(path))
	if !match || filepath.Base(dir) != ".claude" {
		return false
	}
	root := filepath.Dir(dir)
	home, _ := filepath.EvalSymlinks(os.Getenv("HOME"))
	if root == home || root == os.Getenv("HOME") {
		return false
	}
	for _, base := range []string{cwd, os.Getenv("CLAUDE_PROJECT_DIR"), "."} {
		if base == "" {
			continue
		}
		abs, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		real, _ := filepath.EvalSymlinks(abs)
		for _, baseDir := range []string{abs, real} {
			if root == baseDir || strings.HasPrefix(baseDir, root+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func mergeRules(defaults, rules settings) (settings, settings) {
	effective, user := settings{}, settings{}
	for _, key := range ruleLists {
		entries, ok := rules[key]
		if !ok {
			effective[key] = defaults[key]
			continue
		}
		effective[key] = []string{}
		if key == "hard_deny" && !slices.Contains(entries, "$defaults") {
			effective[key] = append(effective[key], defaults[key]...)
		}
		user[key] = []string{}
		for _, entry := range entries {
			if entry == "$defaults" {
				effective[key] = append(effective[key], defaults[key]...)
			} else {
				effective[key] = append(effective[key], entry)
				user[key] = append(user[key], entry)
			}
		}
	}
	return effective, user
}
