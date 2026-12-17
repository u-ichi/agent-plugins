package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
)

type settings map[string][]string

var ruleLists = [...]string{"environment", "allow", "soft_deny", "hard_deny"}

func readAutoMode() settings {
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
	data, err := os.ReadFile(path)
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
