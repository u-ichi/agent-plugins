package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type settings map[string][]string

var ruleLists = [...]string{"environment", "allow", "soft_deny", "hard_deny"}

func readAutoMode() (settings, []string) {
	if path := os.Getenv(prefix + "FILE"); path != "" {
		rules, _ := readRules(path)
		return rules, []string{path}
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil
		}
		dir = filepath.Join(home, ".claude")
	}
	plugins, err := syncedPlugins(filepath.Join(dir, "plugins", "synced"))
	if err != nil {
		return nil, nil
	}
	combined := settings{}
	var paths []string
	for _, plugin := range plugins {
		path := filepath.Join(plugin.dir, "consumer-auto-mode", "settings.json")
		rules, err := readRules(path)
		if err != nil {
			return nil, nil
		}
		if rules == nil {
			continue
		}
		paths = append(paths, path)
		combined.appendRules(rules)
	}
	if len(paths) > 0 {
		return combined, paths
	}
	path := filepath.Join(dir, "settings.json")
	rules, _ := readRules(path)
	return rules, []string{path}
}

func (combined settings) appendRules(rules settings) {
	for key, entries := range rules {
		list := combined[key]
		for _, entry := range entries {
			if entry != "$defaults" || !slices.Contains(list, entry) {
				list = append(list, entry)
			}
		}
		combined[key] = list
	}
}

type syncedPlugin struct {
	name, dir string
}

func syncedPlugins(root string) ([]syncedPlugin, error) {
	accounts, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var plugins []syncedPlugin
	for _, account := range accounts {
		if !account.IsDir() {
			continue
		}
		dir := filepath.Join(root, account.Name())
		generations, err := currentGenerations(dir)
		if err != nil {
			return nil, err
		}
		for name, generation := range generations {
			folder := name
			if generation > 1 {
				folder += "~g" + strconv.Itoa(generation)
			}
			plugins = append(plugins, syncedPlugin{name, filepath.Join(dir, folder)})
		}
	}
	slices.SortStableFunc(plugins, func(a, b syncedPlugin) int { return cmp.Compare(a.name, b.name) })
	return plugins, nil
}

func currentGenerations(dir string) (map[string]int, error) {
	current := map[string]int{}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if os.IsNotExist(err) {
		return directoryGenerations(dir)
	}
	if err != nil {
		return nil, err
	}
	var manifest struct {
		Plugins []struct {
			Name       string          `json:"name"`
			Generation json.RawMessage `json:"generation"`
			Enabled    *bool           `json:"enabled"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	for _, plugin := range manifest.Plugins {
		name := plugin.Name
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			continue
		}
		delete(current, name)
		if plugin.Enabled != nil && !*plugin.Enabled {
			continue
		}
		generation := 1
		if plugin.Generation != nil {
			generation, err = strconv.Atoi(string(plugin.Generation))
			if err != nil || generation < 1 {
				continue
			}
		}
		current[name] = generation
	}
	return current, nil
}

func directoryGenerations(dir string) (map[string]int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	current := map[string]int{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name, suffix, numbered := strings.Cut(entry.Name(), "~g")
		generation := 1
		if numbered {
			generation, err = strconv.Atoi(suffix)
			if err != nil || generation < 2 || strconv.Itoa(generation) != suffix {
				continue
			}
		}
		if current[name] != 0 {
			return nil, errors.New("ambiguous plugin generation")
		}
		current[name] = generation
	}
	return current, nil
}

func readRules(path string) (settings, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var file struct {
		AutoMode map[string]json.RawMessage `json:"autoMode"`
	}
	if err := json.Unmarshal(data, &file); err != nil || file.AutoMode == nil {
		return nil, err
	}
	rules := settings{}
	for _, key := range ruleLists {
		raw, ok := file.AutoMode[key]
		if !ok {
			continue
		}
		var entries []any
		if json.Unmarshal(raw, &entries) != nil || entries == nil {
			return nil, errors.New("invalid rule list")
		}
		rules[key] = make([]string, len(entries))
		for i, entry := range entries {
			text, ok := entry.(string)
			if !ok {
				return nil, errors.New("invalid rule")
			}
			rules[key][i] = text
		}
	}
	return rules, nil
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
