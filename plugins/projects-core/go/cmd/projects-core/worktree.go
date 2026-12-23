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

func worktree(repo, repoDir string) (int, error) {
	base := "."
	if repoDir != "" {
		abs, err := filepath.Abs(repoDir)
		if err != nil {
			return 1, err
		}
		base = abs
	}
	readAtBase := func(rel string) (string, error) {
		return readFile(filepath.Join(base, rel))
	}
	if repo == "" {
		repo = origin(base)
	}
	if !validRepo(repo) {
		return 2, errors.New("usage: projects-core instruction-size --repo <owner>/<name> [--repo-dir <dir>]")
	}
	cfg, _, err := readRepoConfig(readAtBase)
	if err != nil {
		return 1, err
	}
	var projects []string
	seen := map[string]bool{}
	groups := map[string]bool{}
	projectsRoot := filepath.Join(base, "projects")
	err = filepath.WalkDir(projectsRoot, func(path string, d fs.DirEntry, err error) error {
		if path == projectsRoot && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		relPath, relErr := filepath.Rel(base, path)
		if relErr != nil {
			return relErr
		}
		dir := filepath.ToSlash(filepath.Dir(relPath))
		match := d.Name() == "AGENTS.md" || (cfg.SchemaVersion >= 2 && d.Name() == "AGENTS.claude.md")
		if match && dir != "projects" {
			if !seen[dir] {
				seen[dir] = true
				projects = append(projects, dir)
			}
			for p := filepath.ToSlash(filepath.Dir(dir)); p != "."; p = filepath.ToSlash(filepath.Dir(p)) {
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
		next, _, _, _, err := assembleWithConfig(repo, p, "0000000", readAtBase)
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

func runVerify(repo, repoDir string) (int, error) {
	sizeCode, err := worktree(repo, repoDir)
	if err != nil {
		return sizeCode, err
	}
	cfgCode, err := runCheckConfig(repo, repoDir, "", false, true)
	if err != nil {
		return cfgCode, err
	}
	if sizeCode != 0 || cfgCode != 0 {
		return 1, nil
	}
	return 0, nil
}
