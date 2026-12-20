package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"unicode/utf16"
)

func readFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	return string(data), err
}

func worktree(repo string) (int, error) {
	if repo == "" {
		repo = origin(".")
	}
	if !validRepo(repo) {
		return 2, errors.New("usage: projects-core instruction-size --repo <owner>/<name>")
	}
	cfg, _, err := readRepoConfig(readFile)
	if err != nil {
		return 1, err
	}
	var projects []string
	seen := map[string]bool{}
	groups := map[string]bool{}
	err = filepath.WalkDir("projects", func(path string, d fs.DirEntry, err error) error {
		if path == "projects" && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		dir := filepath.Dir(path)
		match := d.Name() == "AGENTS.md" || (cfg.SchemaVersion >= 2 && d.Name() == "AGENTS.claude.md")
		if match && dir != "projects" {
			if !seen[dir] {
				seen[dir] = true
				projects = append(projects, dir)
			}
			for p := filepath.Dir(dir); p != "."; p = filepath.Dir(p) {
				groups[p] = true
			}
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	sort.Strings(projects)
	status := 0
	for _, p := range projects {
		if groups[p] {
			continue
		}
		next, _, _, _, err := assembleWithConfig(repo, p, "0000000", readFile)
		if err != nil {
			return 1, err
		}
		n := len(utf16.Encode([]rune(next)))
		mark := "OK"
		if n > 16000 {
			mark = "上限超え"
			status = 1
		}
		fmt.Printf("%s: %d / 16000 文字（残り %d） %s\n", p, n, 16000-n, mark)
	}
	return status, nil
}
