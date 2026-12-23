package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"projectscore/internal/hooks/configsync"
	"projectscore/internal/hooks/instructionrefresh"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

const usage = "usage: projects-core {init --repo <owner>/<name> --project <directory> [--repo-dir <dir>] [--current <file>] [--reflect] | init --remove | reflect [--repo-dir <dir>] | instructions-unchanged [--repo-dir <dir>] [ref] | instruction-size [--repo <owner>/<name>] [--repo-dir <dir>] | check-config [--repo <owner>/<name>] [--repo-dir <dir>] [--ref <ref>] [--json] [--strict] | verify [--repo <owner>/<name>] [--repo-dir <dir>] | hook config-sync | hook instruction-refresh [1|2]}"

func invalid() (int, error) { return 2, errors.New(usage) }
func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	if len(args) == 0 {
		return invalid()
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var repo, project, currentPath, repoDir, ref string
	var remove, reflectAfterInit, jsonOut, strict bool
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
		fs.StringVar(&project, "project", "", "")
		fs.BoolVar(&remove, "remove", false, "")
		fs.BoolVar(&reflectAfterInit, "reflect", false, "")
		fs.Func("current", "", nonEmptyPath(&currentPath))
		fs.Func("repo-dir", "", nonEmptyPath(&repoDir))
		fs.StringVar(&repo, "repo", "", "")
	case "instruction-size", "verify":
		fs.StringVar(&repo, "repo", "", "")
		fs.Func("repo-dir", "", nonEmptyPath(&repoDir))
	case "check-config":
		fs.StringVar(&repo, "repo", "", "")
		fs.Func("repo-dir", "", nonEmptyPath(&repoDir))
		fs.StringVar(&ref, "ref", "", "")
		fs.BoolVar(&jsonOut, "json", false, "")
		fs.BoolVar(&strict, "strict", false, "")
	case "reflect", "instructions-unchanged":
		fs.Func("repo-dir", "", nonEmptyPath(&repoDir))
	case "hook":
	default:
		return invalid()
	}
	if err := fs.Parse(args[1:]); err != nil {
		return invalid()
	}
	args = fs.Args()
	switch cmd {
	case "hook":
		if len(args) > 0 && args[0] == "instruction-refresh" {
			return instructionrefresh.Run(args[1:], os.Stdin, os.Stdout), nil
		}
		if len(args) != 1 || args[0] != "config-sync" {
			return invalid()
		}
	case "instructions-unchanged":
		if len(args) > 1 {
			return invalid()
		}
	default:
		if len(args) != 0 {
			return invalid()
		}
	}
	if cmd == "init" && ((!remove && (!validRepo(repo) || !validProject(project))) || (remove && fs.NFlag() != 1)) {
		return invalid()
	}
	if repo != "" && !validRepo(repo) {
		return invalid()
	}
	if cmd == "instruction-size" {
		return worktree(repo, repoDir)
	}
	if cmd == "verify" {
		return runVerify(repo, repoDir)
	}
	if cmd == "check-config" {
		return runCheckConfig(repo, repoDir, ref, jsonOut, strict)
	}
	dir, err := filepath.Abs(env("PROJECTS_CORE_DIR", "/mnt/project-files/projects-core"))
	if err != nil {
		if cmd == "instructions-unchanged" {
			return failure(cmd, err)
		}
		return 1, err
	}
	s := state{dir: dir}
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
		cfg, _, cfgErr := readRepoConfig(fromGit(c.dir, mainRef))
		if cfgErr != nil {
			c.close()
			return 1, cfgErr
		}
		e = hasProjectInstructionsInGit(c.dir, project, cfg.SchemaVersion)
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
			for _, name := range []string{"repo", "repo-dir"} {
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
		for _, name := range []string{"requested", "applied-sha", migrationNoticeFile} {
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
		if !reflectAfterInit {
			return 0, nil
		}
		cmd = "reflect"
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
	case "instructions-unchanged":
		ref := mainRef
		if len(args) == 1 {
			ref = args[0]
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
		fmt.Printf("失敗: projects-core %s が止まった（%s）\n", cmd, strings.Join(strings.Fields(err.Error()), " "))
		return 0, nil
	}
	return 1, err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
