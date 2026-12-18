package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"projectscore2/internal/hooks/configsync"
)

const (
	claudeMaxUnits      = 16000
	defaultOrcaMaxBytes = 65536
)

type state struct {
	dir          string
	repo         string
	project      string
	target       string
	orcaProject  string
	repoDir      string
	savedRepoDir string
	requestOnly  bool
}

func (s state) read(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	return string(data), err
}

func (s state) optional(name string) (string, error) {
	v, e := s.read(name)
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	return v, e
}

func (s state) write(name, value string) error {
	f, err := os.CreateTemp(s.dir, ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(value)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, name))
}

var sourceSHA = regexp.MustCompile(`(?m)^(原文: [^@\s]+@)[0-9a-fA-F]{7,40}(（)`)

func same(a, b string) bool {
	return sourceSHA.ReplaceAllString(a, "${1}${2}") == sourceSHA.ReplaceAllString(b, "${1}${2}")
}

func (s state) effectiveTarget() string {
	if s.target == targetOrca {
		return targetOrca
	}
	return targetClaude
}

func (s state) unchanged(ref string) (bool, error) {
	current, err := s.read("current.md")
	currentMissing := errors.Is(err, os.ErrNotExist)
	if err != nil && !currentMissing {
		return false, err
	}
	c, err := findRepo(s.repo, s.repoDir, s.savedRepoDir)
	if err != nil {
		return false, err
	}
	defer c.close()
	sha, err := git(c.dir, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return false, fmt.Errorf("%s: %w", ref, err)
	}
	next, _, err := assemble(s.repo, s.project, "0000000", s.effectiveTarget(), fromGit(c.dir, strings.TrimSpace(sha)))
	if err != nil {
		return false, err
	}
	return !currentMissing && same(current, next), nil
}

type requestRecord struct {
	SHA     string
	At      time.Time
	Retried bool
	Limit   bool
}

func configuredOrcaMaxBytes() int {
	if raw := strings.TrimSpace(os.Getenv("PROJECTS_CORE2_ORCA_MAX_BYTES")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return defaultOrcaMaxBytes
}

func orcaProjectsBin() (string, bool) {
	if env := strings.TrimSpace(os.Getenv("ORCA_PROJECTS_BIN")); env != "" {
		if resolved, err := exec.LookPath(env); err == nil {
			return resolved, true
		}
		if st, err := os.Stat(env); err == nil && !st.IsDir() {
			return env, true
		}
		return "", false
	}
	if resolved, err := exec.LookPath("orca-projects"); err == nil {
		return resolved, true
	}
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "orca-projects"))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "orca-projects"))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, true
		}
	}
	return "", false
}

func runOrcaProjectsUpdate(bin, orcaProject, instructionsFile, repoDir, sha string) error {
	args := []string{
		"project", "update-settings",
		"--project", orcaProject,
		"--instructions-file", instructionsFile,
		"--config-repo-dir", repoDir,
		"--sha", sha,
	}
	cmd := exec.Command(bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return fmt.Errorf("%w: %s", err, detail)
		}
		return err
	}
	return nil
}

func (s state) reflect() (string, error) {
	c, err := findRepo(s.repo, s.repoDir, s.savedRepoDir)
	if err != nil {
		return "", err
	}
	defer c.close()
	if err = fetchMain(c.dir); err != nil {
		return "", err
	}
	ref, err := git(c.dir, "rev-parse", "--short=7", mainRef)
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(ref)
	target := s.effectiveTarget()
	next, paths, err := assemble(s.repo, s.project, sha, target, fromGit(c.dir, sha))
	if err != nil {
		return "", err
	}
	nextPath := filepath.Join(s.dir, "next.md")
	if err = s.write("next.md", next); err != nil {
		return "", err
	}
	current, err := s.optional("current.md")
	if err != nil {
		return "", err
	}
	applied, err := s.optional("applied-sha")
	if err != nil {
		return "", err
	}
	applied = strings.TrimSpace(applied)

	if same(next, current) {
		// On Orca targets, even when AGENTS.md text did not change, a new main commit may have updated skills or plugins.
		if target == targetOrca && applied != sha && !s.requestOnly && s.orcaProject != "" {
			if bin, ok := orcaProjectsBin(); ok {
				if err := runOrcaProjectsUpdate(bin, s.orcaProject, nextPath, c.dir, sha); err != nil {
					return "", err
				}
			}
		}
		if current != next && current != "" {
			if err := s.write("current.md", next); err != nil {
				return "", err
			}
		}
		return "反映 変わりなし " + sha, s.write("applied-sha", sha)
	}

	raw, err := s.optional("requested")
	if err != nil {
		return "", err
	}
	var rec requestRecord
	if raw != "" {
		if err = json.Unmarshal([]byte(raw), &rec); err != nil {
			return "", err
		}
	}
	now := time.Now().UTC()

	var overLimit bool
	var limitMessage string
	if target == targetOrca {
		maxBytes := configuredOrcaMaxBytes()
		if len(next) > maxBytes {
			overLimit = true
			limitMessage = strings.NewReplacer(
				"{sha}", sha,
				"{limit}", strconv.Itoa(maxBytes),
				"{bytes}", strconv.Itoa(len(next)),
			).Replace(orcaLimitNote)
		}
	} else {
		n := len(utf16.Encode([]rune(next)))
		if n > claudeMaxUnits {
			overLimit = true
			limitMessage = strings.NewReplacer(
				"{sha}", sha,
				"{characters}", strconv.Itoa(n),
			).Replace(claudeLimitNote)
		}
	}

	if overLimit {
		status := "反映 " + sha + " 上限超え"
		if rec.SHA == sha && rec.Limit {
			return status, nil
		}
		rec = requestRecord{SHA: sha, At: now, Limit: true}
		record, err := json.Marshal(rec)
		if err != nil {
			return "", err
		}
		return status + "\n" + limitMessage, s.write("requested", string(record))
	}

	// Direct local application for Orca when orca-projects CLI and project name are available.
	if target == targetOrca && !s.requestOnly && s.orcaProject != "" {
		if bin, ok := orcaProjectsBin(); ok {
			if err := runOrcaProjectsUpdate(bin, s.orcaProject, nextPath, c.dir, sha); err != nil {
				return "", err
			}
			if err := configsync.CommitText(s.dir, next, s.write); err != nil {
				return "", err
			}
			return "反映 " + sha + "（適用した）", nil
		}
	}

	retry := rec.SHA == sha && !rec.Limit
	if retry {
		age := now.Sub(rec.At)
		if age < 3*time.Hour || applied == sha {
			return "反映 " + sha + " 依頼済み", nil
		}
		if rec.Retried || age >= 6*time.Hour {
			if applied == "" {
				applied = "なし"
			}
			return fmt.Sprintf("失敗: %s の置き換えを確認できない（applied-sha は %s）", sha, applied), nil
		}
	}

	revision, count := sha, "-1"
	if applied != "" {
		if _, e := git(c.dir, "cat-file", "-e", applied+"^{commit}"); e == nil {
			revision, count = applied+".."+sha, "-5"
		}
	}
	var log string
	if len(paths) > 0 {
		args := []string{"--literal-pathspecs", "log", "--format=%h %s", count, revision, "--"}
		logOut, logErr := git(c.dir, append(args, paths...)...)
		if logErr != nil {
			return "", logErr
		}
		log = strings.ReplaceAll(strings.TrimSpace(logOut), "\n", "、")
	}
	if log == "" {
		log = sha
	}

	var message string
	if target == targetOrca {
		projectFlag := ""
		orcaProjectFlag := ""
		if s.orcaProject != "" {
			projectFlag = " --project " + s.orcaProject
			orcaProjectFlag = " --orca-project " + s.orcaProject
		}
		message = strings.NewReplacer(
			"{sha}", sha,
			"{next}", nextPath,
			"{log}", log,
			"{project_flag}", projectFlag,
			"{orca_project_flag}", orcaProjectFlag,
		).Replace(orcaRequestText)
	} else {
		message = strings.NewReplacer(
			"{sha}", sha,
			"{next}", nextPath,
			"{log}", log,
		).Replace(claudeRequestText)
	}
	rec = requestRecord{SHA: sha, At: now, Retried: retry}
	record, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	return "反映 " + sha + "（依頼した）\n" + message, s.write("requested", string(record))
}
