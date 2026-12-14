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

func isProjectInstructionFile(name string) bool {
	return name == "AGENTS.md" || name == "AGENTS.claude.md" || name == "AGENTS.orca.md"
}

func checkInstructionSize(repo, targetMode string, orcaMaxBytes int) (int, error) {
	if repo == "" {
		repo = origin(".")
	}
	if !validRepo(repo) {
		return 2, errors.New("usage: project-config-core instruction-size --repo <owner>/<name> [--target claude|orca|all]")
	}
	if orcaMaxBytes <= 0 {
		orcaMaxBytes = configuredOrcaMaxBytes()
	}

	projectSet := map[string]bool{}
	groups := map[string]bool{}
	hasTargetSpecific := false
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
		if d.Name() == "AGENTS.claude.md" || d.Name() == "AGENTS.orca.md" {
			hasTargetSpecific = true
		}
		dir := filepath.Dir(path)
		if isProjectInstructionFile(d.Name()) && dir != "projects" {
			projectSet[dir] = true
			for p := filepath.Dir(dir); p != "."; p = filepath.Dir(p) {
				groups[p] = true
			}
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	if !hasTargetSpecific {
		for _, rootExtra := range []string{"AGENTS.claude.md", "AGENTS.orca.md"} {
			if exists(rootExtra) {
				hasTargetSpecific = true
			}
		}
	}

	var projects []string
	for p := range projectSet {
		projects = append(projects, p)
	}
	sort.Strings(projects)

	mode := targetMode
	if mode == "" {
		if hasTargetSpecific {
			mode = "all"
		} else {
			mode = targetClaude
		}
	}
	if mode != targetClaude && mode != targetOrca && mode != "all" {
		return 2, errors.New("usage: project-config-core instruction-size [--repo <owner>/<name>] [--target claude|orca|all]")
	}

	status := 0
	for _, p := range projects {
		if groups[p] {
			continue
		}
		if mode == targetClaude || mode == "all" {
			next, _, err := assemble(repo, p, "0000000", targetClaude, readFile)
			if err != nil {
				return 1, err
			}
			n := len(utf16.Encode([]rune(next)))
			mark := "OK"
			if n > claudeMaxUnits {
				mark = "上限超え"
				status = 1
			}
			label := p
			if mode == "all" {
				label = p + " [claude]"
			}
			fmt.Printf("%s: %d / %d 文字（残り %d） %s\n", label, n, claudeMaxUnits, claudeMaxUnits-n, mark)
		}
		if mode == targetOrca || mode == "all" {
			next, _, err := assemble(repo, p, "0000000", targetOrca, readFile)
			if err != nil {
				return 1, err
			}
			b := len(next)
			mark := "OK"
			if b > orcaMaxBytes {
				mark = "上限超え"
				status = 1
			}
			fmt.Printf("%s [orca]: %d / %d バイト（残り %d） %s\n", p, b, orcaMaxBytes, orcaMaxBytes-b, mark)
		}
	}
	return status, nil
}
