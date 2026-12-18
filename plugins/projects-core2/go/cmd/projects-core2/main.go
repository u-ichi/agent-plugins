package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"projectscore2/internal/binding"
	"projectscore2/internal/hooks/configsync"
	"projectscore2/internal/hooks/instructionrefresh"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

const usage = "usage: projects-core2 {init --repo <owner>/<name> --project <directory> [--target claude|orca] [--orca-project <name>] [--repo-dir <dir>] [--current <file>] | init --remove [--orca-project <name>] | reflect [--orca-project <name>] [--repo-dir <dir>] [--request-only] | record-applied [--orca-project <name>] [--file <path>] | instructions-unchanged [--orca-project <name>] [--repo-dir <dir>] [ref] | instruction-size [--repo <owner>/<name>] [--target claude|orca|all] [--orca-max-bytes <bytes>] | bind-worktree --cwd <dir> --instructions <file> [--skills-root <dir>] [--project <name>] | bind-worktree --unbind --cwd <dir> | resolve-worktree --cwd <dir> | hook config-sync | hook instruction-refresh [1|2]}"

func invalid() (int, error) { return 2, errors.New(usage) }

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func resolveStateDir(orcaProject string) (string, error) {
	if explicit := os.Getenv("PROJECTS_CORE2_DIR"); explicit != "" {
		return filepath.Abs(explicit)
	}
	if orcaProject != "" {
		return filepath.Abs(filepath.Join(binding.OrcaProjectsRoot(), "projects", orcaProject, "config-sync"))
	}
	if legacy := os.Getenv("PROJECTS_CORE_DIR"); legacy != "" {
		return filepath.Abs(legacy)
	}
	return filepath.Abs("/mnt/project-files/projects-core2")
}

func run(args []string) (int, error) {
	if len(args) == 0 {
		return invalid()
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repo, project, currentPath string
		repoDir                    string
		targetFlag, orcaProject    string
		appliedFile                string
		bindCWD, bindInst          string
		bindSkills, bindProject    string
		orcaMaxBytes               int
		remove, requestOnly        bool
		unbind                     bool
	)

	nonEmptyPath := func(dst *string) func(string) error {
		return func(path string) error {
			if path == "" {
				return errors.New("empty path")
			}
			*dst = path
			return nil
		}
	}

	switch cmd {
	case "init":
		fs.StringVar(&repo, "repo", "", "")
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&targetFlag, "target", "", "")
		fs.StringVar(&orcaProject, "orca-project", "", "")
		fs.BoolVar(&remove, "remove", false, "")
		fs.Func("current", "", nonEmptyPath(&currentPath))
		fs.Func("repo-dir", "", nonEmptyPath(&repoDir))
	case "instruction-size":
		fs.StringVar(&repo, "repo", "", "")
		fs.StringVar(&targetFlag, "target", "", "")
		fs.IntVar(&orcaMaxBytes, "orca-max-bytes", 0, "")
	case "reflect":
		fs.StringVar(&orcaProject, "orca-project", "", "")
		fs.BoolVar(&requestOnly, "request-only", false, "")
		fs.Func("repo-dir", "", nonEmptyPath(&repoDir))
	case "record-applied":
		fs.StringVar(&orcaProject, "orca-project", "", "")
		fs.StringVar(&appliedFile, "file", "", "")
	case "instructions-unchanged":
		fs.StringVar(&orcaProject, "orca-project", "", "")
		fs.Func("repo-dir", "", nonEmptyPath(&repoDir))
	case "bind-worktree":
		fs.StringVar(&bindCWD, "cwd", "", "")
		fs.StringVar(&bindInst, "instructions", "", "")
		fs.StringVar(&bindSkills, "skills-root", "", "")
		fs.StringVar(&bindProject, "project", "", "")
		fs.BoolVar(&unbind, "unbind", false, "")
	case "resolve-worktree":
		fs.StringVar(&bindCWD, "cwd", "", "")
	case "hook":
	default:
		return invalid()
	}

	if err := fs.Parse(args[1:]); err != nil {
		return invalid()
	}
	rest := fs.Args()

	switch cmd {
	case "hook":
		if len(rest) > 0 && rest[0] == "instruction-refresh" {
			return instructionrefresh.Run(rest[1:], os.Stdin, os.Stdout), nil
		}
		if len(rest) != 1 || rest[0] != "config-sync" {
			return invalid()
		}
	case "instructions-unchanged":
		if len(rest) > 1 {
			return invalid()
		}
	case "bind-worktree":
		if len(rest) != 0 || bindCWD == "" {
			return invalid()
		}
		if unbind {
			if bindInst != "" || bindSkills != "" || bindProject != "" {
				return invalid()
			}
			if err := binding.Remove(bindCWD); err != nil {
				return 1, err
			}
			return 0, nil
		}
		if bindInst == "" {
			return invalid()
		}
		dest, err := binding.Save(bindCWD, bindInst, bindSkills, bindProject)
		if err != nil {
			return 1, err
		}
		fmt.Println(dest)
		return 0, nil
	case "resolve-worktree":
		if len(rest) != 0 || bindCWD == "" {
			return invalid()
		}
		b, err := binding.Lookup(bindCWD)
		if err != nil {
			return 1, err
		}
		if b == nil {
			return 1, nil
		}
		enc := json.NewEncoder(os.Stdout)
		if err := enc.Encode(b); err != nil {
			return 1, err
		}
		return 0, nil
	default:
		if len(rest) != 0 {
			return invalid()
		}
	}

	if orcaProject == "" {
		orcaProject = strings.TrimSpace(os.Getenv("ORCA_PROJECT"))
	}
	if orcaProject != "" && !validOrcaProject(orcaProject) {
		return invalid()
	}

	if cmd == "instruction-size" {
		return checkInstructionSize(repo, targetFlag, orcaMaxBytes)
	}

	if cmd == "init" {
		if remove {
			if repo != "" || project != "" || currentPath != "" || targetFlag != "" || repoDir != "" {
				return invalid()
			}
		} else {
			if !validRepo(repo) || !validProject(project) {
				return invalid()
			}
			if targetFlag == "" {
				if orcaProject != "" {
					targetFlag = targetOrca
				} else {
					targetFlag = targetClaude
				}
			}
			if !validTarget(targetFlag) {
				return invalid()
			}
			if targetFlag == targetClaude && orcaProject != "" {
				return invalid()
			}
		}
	}

	dir, err := resolveStateDir(orcaProject)
	if err != nil {
		if cmd == "instructions-unchanged" {
			return failure(cmd, err)
		}
		return 1, err
	}
	s := state{dir: dir, requestOnly: requestOnly}

	var current []byte
	var savedRepoDir string
	if cmd == "init" && !remove {
		if currentPath != "" {
			current, err = os.ReadFile(currentPath)
			if err != nil {
				return 1, err
			}
			if len(current) == 0 {
				return 1, fmt.Errorf("%s: empty file", currentPath)
			}
			if !utf8.Valid(current) {
				return 1, fmt.Errorf("%s: invalid UTF-8", currentPath)
			}
		}
		c, e := findRepo(repo, repoDir, "")
		if e != nil {
			return 1, e
		}
		if repoDir != "" {
			savedRepoDir = c.dir
		}
		if e = fetchMain(c.dir); e != nil {
			c.close()
			return 1, e
		}
		e = hasProjectInstructionsInGit(c.dir, project, targetFlag)
		c.close()
		if e != nil {
			return 1, e
		}
		if err = os.MkdirAll(dir, 0700); err != nil {
			return 1, err
		}
	}

	lock, err := lockDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		printUnconfigured(cmd)
		return 0, nil
	}
	if err != nil {
		return failure(cmd, err)
	}
	defer lock.Close()

	if cmd == "init" {
		configured := exists(filepath.Join(dir, "repo")) && exists(filepath.Join(dir, "project-dir"))
		if err = os.Remove(filepath.Join(dir, "project-dir")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return 1, err
		}
		if remove {
			for _, name := range []string{"repo", "repo-dir", "target", "orca-project"} {
				if err = os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
					return 1, err
				}
			}
			previous := filepath.Join(dir, "previous.md")
			info, err := os.Stat(previous)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return 1, err
			}
			if err == nil && info.Mode().IsRegular() {
				fmt.Printf("直前の指示: %s\n", previous)
			}
			beforeInit := filepath.Join(dir, "before-init.md")
			info, err = os.Stat(beforeInit)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return 1, err
			}
			if err == nil && info.Mode().IsRegular() {
				fmt.Printf("切り替え前: %s\n", beforeInit)
			}
			return 0, nil
		}
		if !configured {
			if err = s.write("before-init.md", string(current)); err != nil {
				return 1, err
			}
		}
		for _, name := range []string{"requested", "applied-sha"} {
			if err = os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return 1, err
			}
		}
		if current != nil {
			err = s.write("current.md", string(current))
		} else if err = os.Remove(filepath.Join(dir, "current.md")); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return 1, err
		}
		if err = s.write("repo", repo+"\n"); err != nil {
			return 1, err
		}
		if savedRepoDir != "" {
			err = s.write("repo-dir", savedRepoDir+"\n")
		} else if err = os.Remove(filepath.Join(dir, "repo-dir")); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return 1, err
		}
		if err = s.write("project-dir", project+"\n"); err != nil {
			return 1, err
		}
		if err = s.write("target", targetFlag+"\n"); err != nil {
			return 1, err
		}
		if orcaProject != "" {
			err = s.write("orca-project", orcaProject+"\n")
		} else if err = os.Remove(filepath.Join(dir, "orca-project")); errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return 1, err
		}
		return 0, nil
	}

	r, err := s.optional("repo")
	if err != nil {
		return failure(cmd, err)
	}
	p, err := s.optional("project-dir")
	if err != nil {
		return failure(cmd, err)
	}
	if r == "" || p == "" {
		printUnconfigured(cmd)
		return 0, nil
	}
	s.repo, s.project = strings.TrimSpace(r), strings.TrimSpace(p)
	if !validRepo(s.repo) || !validProject(s.project) {
		return failure(cmd, errors.New("invalid repo or project-dir"))
	}
	storedTarget, err := s.optional("target")
	if err != nil {
		return failure(cmd, err)
	}
	storedTarget = strings.TrimSpace(storedTarget)
	if storedTarget == "" {
		storedTarget = targetClaude
	}
	if !validTarget(storedTarget) {
		return failure(cmd, errors.New("invalid target"))
	}
	s.target = storedTarget

	storedOrcaProject, err := s.optional("orca-project")
	if err != nil {
		return failure(cmd, err)
	}
	storedOrcaProject = strings.TrimSpace(storedOrcaProject)
	if storedOrcaProject != "" {
		s.orcaProject = storedOrcaProject
	} else if orcaProject != "" {
		s.orcaProject = orcaProject
	}

	storedRepoDir, err := s.optional("repo-dir")
	if err != nil {
		return failure(cmd, err)
	}
	s.repoDir = repoDir
	s.savedRepoDir = strings.TrimSpace(storedRepoDir)

	switch cmd {
	case "reflect":
		msg, e := s.reflect()
		if e != nil {
			return failure(cmd, e)
		}
		fmt.Println(msg)
	case "record-applied":
		src := appliedFile
		if src == "" {
			src = filepath.Join(dir, "next.md")
		}
		raw, readErr := os.ReadFile(src)
		if readErr != nil {
			return 1, readErr
		}
		if len(raw) == 0 || !utf8.Valid(raw) {
			return 1, fmt.Errorf("%s: invalid or empty UTF-8", src)
		}
		if err := configsync.CommitText(dir, string(raw), s.write); err != nil {
			return 1, err
		}
	case "instructions-unchanged":
		ref := mainRef
		if len(rest) == 1 {
			ref = rest[0]
		}
		unchanged, err := s.unchanged(ref)
		if err != nil {
			return failure(cmd, err)
		}
		if unchanged {
			fmt.Println("変わりなし")
		} else {
			fmt.Println("変わった")
		}
	case "hook":
		return configsync.Run(dir, s.write), nil
	}
	return 0, nil
}

func printUnconfigured(cmd string) {
	switch cmd {
	case "reflect":
		fmt.Println("反映 未設定")
	case "instructions-unchanged":
		fmt.Println("未設定")
	}
}

func failure(cmd string, err error) (int, error) {
	switch cmd {
	case "reflect", "instructions-unchanged":
		fmt.Printf("失敗: projects-core2 %s が止まった（%s）\n", cmd, strings.Join(strings.Fields(err.Error()), " "))
		return 0, nil
	}
	return 1, err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
