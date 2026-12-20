package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

type state struct{ dir, repo, project, repoDir, savedRepoDir string }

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
	rev := strings.TrimSpace(sha)
	read := fromGit(c.dir, rev)
	next, _, cfg, hasCfg, err := assembleWithConfig(s.repo, s.project, "0000000", read)
	if err != nil {
		return false, err
	}
	if currentMissing || !same(current, next) {
		return false, nil
	}
	findings, err := evaluateConfigMigrations(configCheckContext{
		Repo:      s.repo,
		Project:   s.project,
		SHA:       rev,
		Config:    cfg,
		HasConfig: hasCfg,
		Read:      read,
	})
	if err != nil {
		return false, err
	}
	if len(findings) > 0 {
		noticeState, err := s.loadMigrationNoticeState()
		if err != nil {
			return false, err
		}
		due, _ := reconcileMigrationNotices(&noticeState, findings, migrationNow(), migrationNoticeCooldown)
		if len(due) > 0 {
			return false, nil
		}
	}
	return true, nil
}

type requestRecord struct {
	SHA     string
	At      time.Time
	Retried bool
	Limit   bool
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
	read := fromGit(c.dir, sha)
	next, paths, cfg, hasCfg, err := assembleWithConfig(s.repo, s.project, sha, read)
	if err != nil {
		return "", err
	}
	findings, err := evaluateConfigMigrations(configCheckContext{
		Repo:      s.repo,
		Project:   s.project,
		SHA:       sha,
		Config:    cfg,
		HasConfig: hasCfg,
		Read:      read,
	})
	if err != nil {
		return "", err
	}
	now := migrationNow()
	noticeState, err := s.loadMigrationNoticeState()
	if err != nil {
		return "", err
	}
	due, pruned := reconcileMigrationNotices(&noticeState, findings, now, migrationNoticeCooldown)

	if hasBlockingFinding(findings) {
		if len(due) > 0 {
			recordMigrationNotices(&noticeState, due, sha, now)
			if err = s.saveMigrationNoticeState(noticeState); err != nil {
				return "", err
			}
			return "反映 " + sha + " 設定移行待ち（依頼した）\n" + formatMigrationRequest(s.repo, sha, due, true), nil
		}
		if pruned {
			if err = s.saveMigrationNoticeState(noticeState); err != nil {
				return "", err
			}
		}
		return "反映 " + sha + " 設定移行待ち（依頼済み）", nil
	}

	if err = s.write("next.md", next); err != nil {
		return "", err
	}
	current, err := s.optional("current.md")
	if err != nil {
		return "", err
	}
	if same(next, current) {
		if err = s.write("applied-sha", sha); err != nil {
			return "", err
		}
		if len(due) > 0 {
			recordMigrationNotices(&noticeState, due, sha, now)
			if err = s.saveMigrationNoticeState(noticeState); err != nil {
				return "", err
			}
			return "反映 変わりなし " + sha + "（設定移行を依頼した）\n" + formatMigrationRequest(s.repo, sha, due, false), nil
		}
		if pruned {
			if err = s.saveMigrationNoticeState(noticeState); err != nil {
				return "", err
			}
		}
		return "反映 変わりなし " + sha, nil
	}
	if pruned {
		if err = s.saveMigrationNoticeState(noticeState); err != nil {
			return "", err
		}
	}
	applied, err := s.optional("applied-sha")
	if err != nil {
		return "", err
	}
	applied = strings.TrimSpace(applied)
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
	status := "反映 " + sha + "（依頼した）"
	var message string
	n := len(utf16.Encode([]rune(next)))
	if n > 16000 {
		status = "反映 " + sha + " 上限超え"
		if rec.SHA == sha && rec.Limit {
			return status, nil
		}
		message = strings.NewReplacer("{sha}", sha, "{characters}", strconv.Itoa(n)).Replace(limitNote)
		rec = requestRecord{SHA: sha, At: now, Limit: true}
	} else {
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
		args := []string{"--literal-pathspecs", "log", "--format=%h %s", count, revision, "--"}
		log, err := git(c.dir, append(args, paths...)...)
		if err != nil {
			return "", err
		}
		log = strings.ReplaceAll(strings.TrimSpace(log), "\n", "、")
		if log == "" {
			log = sha
		}
		message = strings.NewReplacer("{sha}", sha, "{next}", filepath.Join(s.dir, "next.md"), "{log}", log).Replace(requestText)
		rec = requestRecord{SHA: sha, At: now, Retried: retry}
	}
	record, err := json.Marshal(rec)
	if err != nil {
		return "", err
	}
	return status + "\n" + message, s.write("requested", string(record))
}
