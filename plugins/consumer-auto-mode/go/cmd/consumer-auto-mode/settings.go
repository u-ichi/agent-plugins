package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type settings map[string][]string

type autoModeConfig struct {
	rules settings
	files []string
	judge string
}

var ruleLists = [...]string{"environment", "allow", "soft_deny", "hard_deny"}

func readAutoMode() (autoModeConfig, error) {
	var cfg autoModeConfig
	if path := os.Getenv(prefix + "FILE"); path != "" {
		return readConfig(path)
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return cfg, err
		}
		dir = filepath.Join(home, ".claude")
	}
	plugins, err := syncedPlugins(filepath.Join(dir, "plugins", "synced"))
	if err != nil {
		return cfg, err
	}
	cfg.rules = settings{}
	for _, plugin := range plugins {
		path := filepath.Join(plugin.dir, "consumer-auto-mode", "settings.json")
		part, err := readConfig(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return autoModeConfig{}, err
		}
		if len(part.rules) == 0 && part.judge == "" {
			continue
		}
		cfg.files = append(cfg.files, path)
		if part.judge != "" {
			if cfg.judge != "" {
				return autoModeConfig{files: cfg.files}, errors.New("multiple plugins specify consumerAutoModeJudge")
			}
			cfg.judge = part.judge
		}
		cfg.rules.appendRules(part.rules)
	}
	if len(cfg.rules) > 0 {
		for _, key := range []string{"allow", "soft_deny", "hard_deny"} {
			if !slices.Contains(cfg.rules[key], "$defaults") {
				cfg.rules[key] = append([]string{"$defaults"}, cfg.rules[key]...)
			}
		}
		return cfg, nil
	}
	home, err := readConfig(filepath.Join(dir, "settings.json"))
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if cfg.judge != "" {
		home.judge = cfg.judge
		home.files = append(cfg.files, home.files...)
	}
	return home, err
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
	path := filepath.Join(dir, "manifest.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return directoryGenerations(dir)
	}
	if err != nil {
		return nil, err
	}
	current, err := parseManifest(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return current, nil
}

func parseManifest(data []byte) (map[string]int, error) {
	current := map[string]int{}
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
			return nil, fmt.Errorf("%s: ambiguous plugin generation", folder)
		}
		current[name] = generation
	}
	return current, nil
}

func readConfig(path string) (autoModeConfig, error) {
	var cfg autoModeConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	cfg, err = parseConfig(path, data)
	if err != nil {
		return autoModeConfig{files: []string{path}}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

func parseConfig(path string, data []byte) (autoModeConfig, error) {
	var cfg autoModeConfig
	file := struct {
		AutoMode map[string]json.RawMessage `json:"autoMode"`
		Judge    json.RawMessage            `json:"consumerAutoModeJudge"`
	}{AutoMode: make(map[string]json.RawMessage)}
	if err := json.Unmarshal(data, &file); err != nil {
		return cfg, err
	}
	if file.AutoMode == nil {
		return cfg, errors.New("null autoMode")
	}
	cfg.files = []string{path}
	if file.Judge != nil {
		var judge string
		if json.Unmarshal(file.Judge, &judge) != nil || judge == "" {
			return cfg, errors.New("invalid consumerAutoModeJudge")
		}
		if !filepath.IsAbs(judge) {
			judge = filepath.Join(filepath.Dir(path), judge)
		}
		absolute, err := filepath.Abs(judge)
		if err != nil {
			return cfg, err
		}
		cfg.judge = absolute
	}
	cfg.rules = settings{}
	hasRules := false
	for _, key := range ruleLists {
		raw, ok := file.AutoMode[key]
		if !ok {
			continue
		}
		var entries []any
		if json.Unmarshal(raw, &entries) != nil || entries == nil {
			return cfg, errors.New("invalid rule list")
		}
		cfg.rules[key] = make([]string, len(entries))
		for i, entry := range entries {
			text, ok := entry.(string)
			if !ok {
				return cfg, errors.New("invalid rule")
			}
			cfg.rules[key][i] = text
			hasRules = true
		}
	}
	if !hasRules {
		cfg.rules = nil
	}
	return cfg, nil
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
