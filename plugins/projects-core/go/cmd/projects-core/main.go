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

	"projectscore/internal/hooks/automode"
	"projectscore/internal/hooks/configsync"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

const usage = "usage: projects-core {init --repo <owner>/<name> --project <directory> [--current <file>] | init --remove | reflect | instructions-unchanged [ref] | instruction-size [--repo <owner>/<name>] | build-auto-mode-allow [--repo <owner>/<name>] [--check] | hook {config-sync|auto-mode}}"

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
	var repo, project, currentPath string
	var remove, check bool
	switch cmd {
	case "init":
		fs.StringVar(&project, "project", "", "")
		fs.BoolVar(&remove, "remove", false, "")
		fs.Func("current", "", func(path string) error {
			if path == "" {
				return errors.New("empty path")
			}
			currentPath = path
			return nil
		})
		fallthrough
	case "build-auto-mode-allow", "instruction-size":
		fs.StringVar(&repo, "repo", "", "")
		if cmd == "build-auto-mode-allow" {
			fs.BoolVar(&check, "check", false, "")
		}
	case "hook", "reflect", "instructions-unchanged":
	default:
		return invalid()
	}
	if err := fs.Parse(args[1:]); err != nil {
		return invalid()
	}
	args = fs.Args()
	switch cmd {
	case "hook":
		if len(args) != 1 || (args[0] != "auto-mode" && args[0] != "config-sync") {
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
	if cmd == "instruction-size" || cmd == "build-auto-mode-allow" {
		return worktree(cmd, repo, check)
	}
	dir, err := filepath.Abs(env("PROJECTS_CORE_DIR", "/mnt/project-files/projects-core"))
	if err != nil {
		return 1, err
	}
	s := state{dir: dir}
	var current []byte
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
		c, e := findRepo(repo, true)
		if e != nil {
			return 1, e
		}
		if e = fetchMain(c.dir); e != nil {
			c.close()
			return 1, e
		}
		kind, e := git(c.dir, "cat-file", "-t", mainRef+":"+project+"/AGENTS.md")
		c.close()
		if e != nil {
			return 1, e
		}
		if strings.TrimSpace(kind) != "blob" {
			return 1, fmt.Errorf("%s/AGENTS.md is not a file", project)
		}
		if err = os.MkdirAll(dir, 0700); err != nil {
			return 1, err
		}
	}
	lock, err := lockDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		if cmd == "reflect" {
			fmt.Println("反映 未設定")
		}
		return 0, nil
	}
	if err != nil {
		return failure(cmd, args, err)
	}
	defer lock.Close()
	if cmd == "init" {
		configured := exists(filepath.Join(dir, "repo")) && exists(filepath.Join(dir, "project-dir"))
		if err = os.Remove(filepath.Join(dir, "project-dir")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return 1, err
		}
		if remove {
			if err = os.Remove(filepath.Join(dir, "repo")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return 1, err
			}
			previous := filepath.Join(dir, "previous.md")
			info, err := os.Stat(previous)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return 1, err
			}
			if err == nil && info.Mode().IsRegular() {
				fmt.Printf("前の版: %s\n", previous)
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
		if err = s.write("project-dir", project+"\n"); err != nil {
			return 1, err
		}
		return 0, nil
	}
	r, err := s.optional("repo")
	if err != nil {
		return failure(cmd, args, err)
	}
	p, err := s.optional("project-dir")
	if err != nil {
		return failure(cmd, args, err)
	}
	if r == "" || p == "" {
		if cmd == "reflect" {
			fmt.Println("反映 未設定")
		}
		return 0, nil
	}
	s.repo, s.project = strings.TrimSpace(r), strings.TrimSpace(p)
	if !validRepo(s.repo) || !validProject(s.project) {
		return failure(cmd, args, errors.New("invalid repo or project-dir"))
	}
	switch cmd {
	case "reflect":
		msg, e := s.reflect()
		if e != nil {
			return failure(cmd, args, e)
		}
		fmt.Println(msg)
	case "instructions-unchanged":
		ref := mainRef
		if len(args) == 1 {
			ref = args[0]
		}
		if s.unchanged(ref) {
			fmt.Println("変わりなし")
		}
	case "hook":
		if args[0] == "config-sync" {
			return configsync.Run(dir, s.write), nil
		}
		c, e := findRepo(s.repo, false)
		if errors.Is(e, os.ErrNotExist) {
			return 0, nil
		}
		if e != nil {
			return failure(cmd, args, e)
		}
		defer c.close()
		data, e := fromGit(c.dir, mainRef)("auto_mode_allow.json")
		if errors.Is(e, os.ErrNotExist) {
			return 0, nil
		}
		return automode.Run([]byte(data), e), nil
	}
	return 0, nil
}

func failure(cmd string, args []string, err error) (int, error) {
	switch cmd {
	case "reflect":
		fmt.Printf("失敗: projects-core reflect が止まった（%s）\n", strings.Join(strings.Fields(err.Error()), " "))
		return 0, nil
	case "instructions-unchanged":
		return 0, nil
	case "hook":
		if args[0] == "auto-mode" {
			return automode.Run(nil, err), nil
		}
	}
	return 1, err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
