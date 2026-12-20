package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	repoConfigFile          = "projects-core.json"
	legacySchemaVersion     = 1
	currentSchemaVersion    = 2
	migrationNoticeFile     = "config-migrations.json"
	migrationNoticeCooldown = 7 * 24 * time.Hour
)

type repoConfig struct {
	SchemaVersion int `json:"schemaVersion"`
}

type configCheckContext struct {
	Repo      string
	Project   string
	SHA       string
	Config    repoConfig
	HasConfig bool
	Read      func(string) (string, error)
}

type configMigrationFinding struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Blocking bool   `json:"blocking"`
	Reason   string `json:"reason"`
	Action   string `json:"action"`
}

type configMigrationRule struct {
	ID       string
	Title    string
	Blocking bool
	Detect   func(ctx configCheckContext) (reason, action string, matched bool, err error)
}

type migrationNoticeEntry struct {
	ID         string    `json:"id"`
	NotifiedAt time.Time `json:"notifiedAt"`
	SHA        string    `json:"sha,omitempty"`
}

type migrationNoticeState struct {
	Entries map[string]migrationNoticeEntry `json:"entries"`
}

var (
	migrationNow           = func() time.Time { return time.Now().UTC() }
	activeMigrationRules   = defaultConfigMigrationRules
)

// defaultConfigMigrationRules defines the shared declarative registry of config
// schema/layout migrations. Future config format evolutions add a single rule here
// so reflect, instructions-unchanged, and check-config all detect and request
// remediation through the same mechanism.
var defaultConfigMigrationRules = []configMigrationRule{
	{
		ID:       "schema-v2-claude-instructions",
		Title:    "Claude Projects 専用指示の分離構成（schemaVersion 2）への移行",
		Blocking: false,
		Detect:   detectSchemaV2ClaudeInstructions,
	},
}

func readRepoConfig(read func(string) (string, error)) (repoConfig, bool, error) {
	raw, err := read(repoConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		return repoConfig{SchemaVersion: legacySchemaVersion}, false, nil
	}
	if err != nil {
		return repoConfig{}, false, err
	}
	if !utf8.ValidString(raw) {
		return repoConfig{}, true, fmt.Errorf("%s: invalid UTF-8", repoConfigFile)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return repoConfig{}, true, fmt.Errorf("%s: empty file", repoConfigFile)
	}
	var cfg repoConfig
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return repoConfig{}, true, fmt.Errorf("%s: %w", repoConfigFile, err)
	}
	if cfg.SchemaVersion < legacySchemaVersion {
		return repoConfig{}, true, fmt.Errorf("%s: schemaVersion must be >= %d", repoConfigFile, legacySchemaVersion)
	}
	if cfg.SchemaVersion > currentSchemaVersion {
		return repoConfig{}, true, fmt.Errorf("%s: schemaVersion %d is newer than supported (%d); update projects-core", repoConfigFile, cfg.SchemaVersion, currentSchemaVersion)
	}
	return cfg, true, nil
}

func detectSchemaV2ClaudeInstructions(ctx configCheckContext) (string, string, bool, error) {
	if ctx.Config.SchemaVersion >= 2 {
		return "", "", false, nil
	}
	var reason string
	if !ctx.HasConfig {
		reason = "設定リポジトリのルートに `projects-core.json` が無いため、旧来の構成（schemaVersion 1、各階層の `AGENTS.md` のみ連結）として動作しています。"
	} else {
		reason = "`projects-core.json` の `schemaVersion` が 1 のため、旧来の構成（各階層の `AGENTS.md` のみ連結）として動作しています。"
	}
	if ctx.Read != nil {
		candidates := []string{"AGENTS.claude.md"}
		if ctx.Project != "" {
			dir := ""
			for _, part := range strings.Split(ctx.Project, "/") {
				dir = filepath.Join(dir, part)
				candidates = append(candidates, filepath.Join(dir, "AGENTS.claude.md"))
			}
		}
		var found []string
		for _, p := range candidates {
			if _, err := ctx.Read(p); err == nil {
				found = append(found, p)
			}
		}
		if len(found) > 0 {
			reason += fmt.Sprintf("旧来互換モードのため、存在する `%s` は現在読み込まれていません。", strings.Join(found, "`, `"))
		}
	}
	action := "(1) 設定リポジトリのルートおよび `projects/` 配下の `AGENTS.md` を確認し、Claude Projects 専用ルールを他エージェントと分けたい箇所があれば同じ階層の `AGENTS.claude.md` へ分離する（分離が不要な場合は `AGENTS.md` のままで構いません）。" +
		"(2) 設定リポジトリのルートに `projects-core.json`（内容: `{\"schemaVersion\": 2}`）を追加する PR を作成して `main` へ merge する。" +
		"(3) PR 作成前に `projects-core instruction-size` と `projects-core check-config` を実行し、16,000 文字上限と移行項目に問題が無いことを確認する。"
	return reason, action, true, nil
}

func evaluateConfigMigrations(ctx configCheckContext) ([]configMigrationFinding, error) {
	var findings []configMigrationFinding
	for _, rule := range activeMigrationRules {
		reason, action, matched, err := rule.Detect(ctx)
		if err != nil {
			return nil, fmt.Errorf("config migration rule %s: %w", rule.ID, err)
		}
		if !matched {
			continue
		}
		findings = append(findings, configMigrationFinding{
			ID:       rule.ID,
			Title:    rule.Title,
			Blocking: rule.Blocking,
			Reason:   reason,
			Action:   action,
		})
	}
	return findings, nil
}

func hasBlockingFinding(findings []configMigrationFinding) bool {
	for _, f := range findings {
		if f.Blocking {
			return true
		}
	}
	return false
}

func (s state) loadMigrationNoticeState() (migrationNoticeState, error) {
	raw, err := s.optional(migrationNoticeFile)
	if err != nil {
		return migrationNoticeState{}, err
	}
	st := migrationNoticeState{Entries: map[string]migrationNoticeEntry{}}
	if strings.TrimSpace(raw) == "" {
		return st, nil
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		// Recover cleanly from a corrupted cache file so notices never break reflect.
		return migrationNoticeState{Entries: map[string]migrationNoticeEntry{}}, nil
	}
	if st.Entries == nil {
		st.Entries = map[string]migrationNoticeEntry{}
	}
	return st, nil
}

func (s state) saveMigrationNoticeState(st migrationNoticeState) error {
	if len(st.Entries) == 0 {
		err := os.Remove(filepath.Join(s.dir, migrationNoticeFile))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(st); err != nil {
		return err
	}
	return s.write(migrationNoticeFile, buf.String())
}

// reconcileMigrationNotices prunes resolved rule entries and returns findings
// that have not been notified yet or whose cooldown has elapsed.
func reconcileMigrationNotices(st *migrationNoticeState, findings []configMigrationFinding, now time.Time, cooldown time.Duration) (due []configMigrationFinding, pruned bool) {
	active := make(map[string]bool, len(findings))
	for _, f := range findings {
		active[f.ID] = true
		entry, ok := st.Entries[f.ID]
		if !ok || now.Sub(entry.NotifiedAt) >= cooldown {
			due = append(due, f)
		}
	}
	for id := range st.Entries {
		if !active[id] {
			delete(st.Entries, id)
			pruned = true
		}
	}
	return due, pruned
}

func recordMigrationNotices(st *migrationNoticeState, due []configMigrationFinding, sha string, now time.Time) {
	if st.Entries == nil {
		st.Entries = map[string]migrationNoticeEntry{}
	}
	for _, f := range due {
		st.Entries[f.ID] = migrationNoticeEntry{
			ID:         f.ID,
			NotifiedAt: now,
			SHA:        sha,
		}
	}
}

func formatMigrationRequest(repo, sha string, findings []configMigrationFinding, blocking bool) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "設定リポジトリ %s（main %s）で、projects-core の新しい設定構成への修正が必要な項目が見つかりました。", repo, sha)
	if blocking {
		sb.WriteString("この修正が完了するまで、プロジェクト指示の自動反映を一時停止しています。")
	} else {
		sb.WriteString("修正が完了するまでは旧来の互換動作（AGENTS.md のみ連結）を維持します。")
	}
	sb.WriteString("\n")
	for i, f := range findings {
		fmt.Fprintf(&sb, "\n%d. [%s] %s\n", i+1, f.ID, f.Title)
		fmt.Fprintf(&sb, "- 理由: %s\n", f.Reason)
		fmt.Fprintf(&sb, "- 修正手順: %s\n", f.Action)
	}
	fmt.Fprintf(&sb, "\nまず %s の open PR と最新の main を確認し、同じ移行の PR が既にあれば重複して作らず、未対応であれば担当スレッドを立てて修正 PR を作成してください（main に merge されるとこの依頼は自動で止まります）。", repo)
	return sb.String()
}

func runCheckConfig(repo, repoDir, ref string, jsonOut, strict bool) (int, error) {
	var dir string
	if repoDir != "" {
		abs, err := filepath.Abs(repoDir)
		if err != nil {
			return 1, err
		}
		dir = abs
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return 1, err
		}
		dir = cwd
	}
	if repo == "" {
		repo = origin(dir)
	}
	if repo != "" && !validRepo(repo) {
		return 2, errors.New("usage: projects-core check-config [--repo <owner>/<name>] [--repo-dir <dir>] [--ref <ref>] [--json] [--strict]")
	}

	var read func(string) (string, error)
	sha := ""
	if ref != "" {
		resolved, err := git(dir, "rev-parse", "--short=7", "--verify", "--end-of-options", ref+"^{commit}")
		if err != nil {
			return 1, fmt.Errorf("%s: %w", ref, err)
		}
		sha = strings.TrimSpace(resolved)
		read = fromGit(dir, sha)
	} else {
		read = func(rel string) (string, error) {
			data, err := os.ReadFile(filepath.Join(dir, rel))
			return string(data), err
		}
	}

	cfg, hasCfg, err := readRepoConfig(read)
	if err != nil {
		return 1, err
	}
	findings, err := evaluateConfigMigrations(configCheckContext{
		Repo:      repo,
		SHA:       sha,
		Config:    cfg,
		HasConfig: hasCfg,
		Read:      read,
	})
	if err != nil {
		return 1, err
	}

	if jsonOut {
		out := struct {
			SchemaVersion int                      `json:"schemaVersion"`
			HasConfigFile bool                     `json:"hasConfigFile"`
			Findings      []configMigrationFinding `json:"findings"`
		}{
			SchemaVersion: cfg.SchemaVersion,
			HasConfigFile: hasCfg,
			Findings:      findings,
		}
		if out.Findings == nil {
			out.Findings = []configMigrationFinding{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(out); err != nil {
			return 1, err
		}
	} else if len(findings) == 0 {
		fmt.Printf("設定構成: 最新 (schemaVersion %d)\n", cfg.SchemaVersion)
	} else {
		fmt.Printf("設定構成: 移行候補 %d 件 (schemaVersion %d)\n", len(findings), cfg.SchemaVersion)
		for _, f := range findings {
			level := "warning"
			if f.Blocking {
				level = "blocking"
			}
			fmt.Printf("- [%s] (%s) %s: %s\n", f.ID, level, f.Title, f.Reason)
			fmt.Printf("  手順: %s\n", f.Action)
		}
	}

	if hasBlockingFinding(findings) || (strict && len(findings) > 0) {
		return 1, nil
	}
	return 0, nil
}
