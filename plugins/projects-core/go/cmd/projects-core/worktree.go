package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"projectscore/internal/automodeallow"
)

func readFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	return string(data), err
}

func worktree(command, repo string, check bool) (int, error) {
	if repo == "" {
		repo = origin(".")
	}
	if !validRepo(repo) {
		return 2, fmt.Errorf("usage: projects-core %s --repo <owner>/<name>", command)
	}
	var projects, settings []string
	groups := map[string]bool{}
	err := filepath.WalkDir("projects", func(path string, d fs.DirEntry, err error) error {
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
		switch d.Name() {
		case "settings.md":
			settings = append(settings, path)
		case "AGENTS.md":
			if dir != "projects" {
				projects = append(projects, dir)
				for p := filepath.Dir(dir); p != "."; p = filepath.Dir(p) {
					groups[p] = true
				}
			}
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	if command == "build-auto-mode-allow" {
		sort.Strings(settings)
		if _, err := os.Stat("settings.md"); err == nil {
			settings = append([]string{"settings.md"}, settings...)
		} else if !errors.Is(err, os.ErrNotExist) {
			return 1, err
		}
		scope := func(dir string) (string, error) {
			if dir == "." {
				return "every project", nil
			}
			if groups[dir] {
				return "every project under " + dir, nil
			}
			for _, p := range projects {
				if p == dir {
					return "project " + strings.TrimPrefix(dir, "projects/"), nil
				}
			}
			return "", fmt.Errorf("%s/settings.md: no project AGENTS.md", dir)
		}
		if err := automodeallow.Build(repo, settings, scope, check); err != nil {
			return 1, err
		}
		return 0, nil
	}
	sort.Strings(projects)
	status := 0
	for _, p := range projects {
		if groups[p] {
			continue
		}
		next, _, err := assemble(repo, p, "0000000", readFile)
		if err != nil {
			return 1, err
		}
		n := len(next)
		mark := "OK"
		if n > 16000 {
			mark = "上限超え"
			status = 1
		}
		fmt.Printf("%s: %d / 16000 バイト（残り %d） %s\n", p, n, 16000-n, mark)
	}
	return status, nil
}
