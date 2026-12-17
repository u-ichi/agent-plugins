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
		if len(rules) == 0 {
			continue
		}
		paths = append(paths, path)
		combined.appendRules(rules)
	}
	if len(paths) > 0 {
		for _, key := range []string{"allow", "soft_deny", "hard_deny"} {
			if !slices.Contains(combined[key], "$defaults") {
				combined[key] = append([]string{"$defaults"}, combined[key]...)
			}
		}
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

func isDirectory(path string) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

func syncedPlugins(root string) ([]syncedPlugin, error) {
	accounts, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var plugins []syncedPlugin
	for _, account := range accounts {
		dir := filepath.Join(root, account.Name())
		ok, err := isDirectory(dir)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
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
			Generation *int            `json:"generation"`
			Enabled    json.RawMessage `json:"enabled"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	if manifest.Plugins == nil {
		return nil, errors.New("missing plugins array")
	}
	for _, plugin := range manifest.Plugins {
		name := plugin.Name
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			return nil, errors.New("invalid plugin name")
		}
		generation := 1
		if plugin.Generation != nil {
			generation = *plugin.Generation
			if generation < 1 {
				return nil, errors.New("invalid plugin generation")
			}
		}
		switch string(plugin.Enabled) {
		case "", "true":
			current[name] = generation
		case "false":
			delete(current, name)
		default:
			return nil, errors.New("invalid plugin enabled flag")
		}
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
		folder := filepath.Join(dir, entry.Name())
		ok, err := isDirectory(folder)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if _, err := os.Stat(filepath.Join(folder, "consumer-auto-mode", "settings.json")); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, err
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
	file := struct {
		AutoMode map[string]json.RawMessage `json:"autoMode"`
	}{AutoMode: make(map[string]json.RawMessage)}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, err
	}
	if file.AutoMode == nil {
		return nil, errors.New("null autoMode")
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
