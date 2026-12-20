package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"
)

const mainRef = "origin/main"

var slug = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

func validRepo(repo string) bool {
	_, name, _ := strings.Cut(repo, "/")
	return slug.MatchString(repo) && name != "." && name != ".."
}

func validProject(project string) bool {
	return strings.HasPrefix(project, "projects/") && filepath.Clean(project) == project && !strings.Contains(project, "..") && !strings.ContainsAny(project, "\r\n")
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var detail bytes.Buffer
	cmd.Stderr = &detail
	out, err := cmd.Output()
	if err != nil && detail.Len() > 0 {
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(detail.String()))
	}
	return string(out), err
}

func fetchMain(dir string) error {
	_, err := git(dir, "fetch", "-q", "--depth=200", "origin", "main")
	return err
}

func origin(dir string) string {
	raw, err := git(dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	raw = strings.TrimSpace(raw)
	var path string
	if strings.HasPrefix(strings.ToLower(raw), "git@github.com:") {
		path = raw[len("git@github.com:"):]
	} else {
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Host, "github.com") || (u.Scheme != "https" && u.Scheme != "ssh") {
			return ""
		}
		path = strings.TrimPrefix(u.Path, "/")
	}
	path = strings.TrimSuffix(path, ".git")
	if !validRepo(path) {
		return ""
	}
	return path
}

func matches(dir, repo string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return false
	}
	return strings.EqualFold(origin(dir), repo)
}

func lockDir(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

type checkout struct {
	dir  string
	lock *os.File
}

func (c checkout) close() {
	if c.lock != nil {
		c.lock.Close()
	}
}

type repoSearchScope struct {
	roots    []string
	checkCWD bool
}

func repoSearchScopeFor(goos, coreRoot string) (repoSearchScope, error) {
	if coreRoot != "" {
		roots, err := filepath.Glob(coreRoot)
		return repoSearchScope{roots: roots}, err
	}
	if goos == "darwin" {
		return repoSearchScope{checkCWD: true}, nil
	}
	roots, err := filepath.Glob("/home/*")
	return repoSearchScope{roots: roots, checkCWD: true}, err
}

func findRepoInCWD(cwd, repo string) string {
	if cwd == "" {
		return ""
	}
	dir, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	for {
		if matches(dir, repo) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func findLocalRepos(repo string, scope repoSearchScope, cwd string) []string {
	if scope.checkCWD {
		if dir := findRepoInCWD(cwd, repo); dir != "" {
			return []string{dir}
		}
	}
	_, name, _ := strings.Cut(repo, "/")
	var found []string
	seen := map[string]bool{}
	for _, root := range scope.roots {
		parents := []string{root}
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			child := filepath.Join(root, e.Name())
			if _, err := os.Stat(filepath.Join(child, ".git")); err == nil {
				continue
			}
			parents = append(parents, child)
		}
		for _, parent := range parents {
			entries, _ := os.ReadDir(parent)
			for _, e := range entries {
				if strings.EqualFold(e.Name(), name) {
					p := filepath.Join(parent, e.Name())
					if !seen[p] && matches(p, repo) {
						seen[p] = true
						found = append(found, p)
					}
				}
			}
		}
	}
	sort.Strings(found)
	return found
}

func findRepo(repo, explicitDir, savedDir string) (checkout, error) {
	if explicitDir != "" {
		abs, err := filepath.Abs(explicitDir)
		if err != nil {
			return checkout{}, err
		}
		if !matches(abs, repo) {
			return checkout{}, fmt.Errorf("%s: does not match repository %s", abs, repo)
		}
		return checkout{dir: abs}, nil
	}
	if savedDir != "" {
		if abs, err := filepath.Abs(savedDir); err == nil && matches(abs, repo) {
			return checkout{dir: abs}, nil
		}
	}
	_, name, _ := strings.Cut(repo, "/")
	scope, err := repoSearchScopeFor(runtime.GOOS, os.Getenv("PROJECTS_CORE_REPO_ROOT"))
	if err != nil {
		return checkout{}, err
	}
	cwd, _ := os.Getwd()
	if found := findLocalRepos(repo, scope, cwd); len(found) > 0 {
		return checkout{dir: found[0]}, nil
	}
	cache := filepath.Join(os.TempDir(), "projects-core")
	path := filepath.Join(cache, name)
	if err := os.MkdirAll(cache, 0700); err != nil {
		return checkout{}, err
	}
	lock, err := lockDir(cache)
	if err != nil {
		return checkout{}, err
	}
	if matches(path, repo) {
		return checkout{path, lock}, nil
	}
	stage, err := os.MkdirTemp(cache, ".clone-")
	if err != nil {
		lock.Close()
		return checkout{}, err
	}
	defer os.RemoveAll(stage)
	if _, err = git("", "clone", "-q", "--depth=200", "https://github.com/"+repo+".git", stage); err == nil {
		err = os.RemoveAll(path)
	}
	if err == nil {
		err = os.Rename(stage, path)
	}
	if err != nil {
		lock.Close()
		return checkout{}, err
	}
	return checkout{path, lock}, nil
}

func pathsForSchema(project string, schemaVersion int) []string {
	if schemaVersion < 2 {
		result := []string{"AGENTS.md"}
		dir := ""
		for _, part := range strings.Split(project, "/") {
			dir = filepath.Join(dir, part)
			result = append(result, filepath.Join(dir, "AGENTS.md"))
		}
		return result
	}
	result := []string{"AGENTS.md", "AGENTS.claude.md"}
	dir := ""
	for _, part := range strings.Split(project, "/") {
		dir = filepath.Join(dir, part)
		result = append(result, filepath.Join(dir, "AGENTS.md"), filepath.Join(dir, "AGENTS.claude.md"))
	}
	return result
}

func hasProjectInstructionsInGit(dir, project string, schemaVersion int) error {
	if schemaVersion < 2 {
		kind, err := git(dir, "cat-file", "-t", mainRef+":"+project+"/AGENTS.md")
		if err != nil {
			return err
		}
		if strings.TrimSpace(kind) != "blob" {
			return fmt.Errorf("%s/AGENTS.md is not a file", project)
		}
		return nil
	}
	var errs []string
	for _, rel := range []string{project + "/AGENTS.md", project + "/AGENTS.claude.md"} {
		kind, err := git(dir, "cat-file", "-t", mainRef+":"+rel)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", rel, err))
			continue
		}
		if strings.TrimSpace(kind) == "blob" {
			return nil
		}
		errs = append(errs, fmt.Sprintf("%s is not a file", rel))
	}
	return fmt.Errorf("%s has neither AGENTS.md nor AGENTS.claude.md (%s)", project, strings.Join(errs, "; "))
}

func assembleWithConfig(repo, project, sha string, read func(string) (string, error)) (string, []string, repoConfig, bool, error) {
	cfg, hasCfg, err := readRepoConfig(read)
	if err != nil {
		return "", nil, repoConfig{}, false, err
	}
	var out strings.Builder
	var sources []string
	for _, p := range pathsForSchema(project, cfg.SchemaVersion) {
		s, err := read(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", nil, repoConfig{}, false, err
		}
		if len(s) == 0 {
			continue
		}
		if !utf8.ValidString(s) {
			return "", nil, repoConfig{}, false, fmt.Errorf("%s: invalid UTF-8", p)
		}
		out.WriteString(s)
		out.WriteByte('\n')
		sources = append(sources, p)
	}
	fmt.Fprintf(&out, "原文: %s@%s（%s）", repo, sha, strings.Join(sources, " + "))
	return out.String(), sources, cfg, hasCfg, nil
}

func fromGit(dir, ref string) func(string) (string, error) {
	return func(p string) (string, error) {
		// ls-tree distinguishes an absent path from an unreadable revision.
		names, err := git(dir, "ls-tree", "--name-only", ref, "--", ":(literal)"+p)
		if err != nil {
			return "", err
		}
		if names == "" {
			return "", os.ErrNotExist
		}
		return git(dir, "show", ref+":"+p)
	}
}
