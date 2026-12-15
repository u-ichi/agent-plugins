package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/u-ichi/orca-projects/internal/binding"
	"github.com/u-ichi/orca-projects/internal/orcacli"
	"github.com/u-ichi/orca-projects/internal/store"
)

var (
	jstZone             = time.FixedZone("JST", 9*3600)
	hourlyMinutePattern = regexp.MustCompile(`毎時\s*([0-5]?\d)\s*分`)
)

const DefaultHourlyMinute = 17

type EnsureHourlyParams struct {
	Project string
	Minute  *int
	Enabled *bool
}

type HourlyEnsureResult struct {
	Project        string `json:"project"`
	BotName        string `json:"bot_name"`
	AutomationID   string `json:"automation_id,omitempty"`
	AutomationName string `json:"automation_name"`
	Trigger        string `json:"trigger"`
	Enabled        bool   `json:"enabled"`
	Precheck       string `json:"precheck"`
	LookAroundOff  bool   `json:"look_around_off"`
	Action         string `json:"action"` // "created", "updated", "disabled"
}

type HourlyPrecheckParams struct {
	Project    string
	ForceDaily bool
	SkipFetch  bool
}

type HourlyPrecheckResult struct {
	Project       string `json:"project"`
	ShouldRun     bool   `json:"should_run"`
	Reason        string `json:"reason"` // "daily_05_jst", "reflect_error", "no_action_needed", "disabled"
	Reflected     bool   `json:"reflected,omitempty"`
	AppliedSHA    string `json:"applied_sha,omitempty"`
	ReflectOutput string `json:"reflect_output,omitempty"`
	ReflectError  string `json:"reflect_error,omitempty"`
	CheckedAtJST  string `json:"checked_at_jst"`
}

func (svc *Service) resolveConfigRepoDir(rec *store.ProjectRecord) string {
	if rec == nil {
		return ""
	}
	if dir := strings.TrimSpace(rec.ConfigRepoDir); dir != "" {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	root := strings.TrimSpace(rec.ProjectsRoot)
	if root == "" {
		root = svc.ProjectsRoot
	}
	if root != "" {
		repoName := "projects-core-config"
		if strings.TrimSpace(rec.ConfigRepo) != "" {
			parts := strings.Split(strings.TrimSpace(rec.ConfigRepo), "/")
			repoName = parts[len(parts)-1]
		}
		cand := filepath.Join(root, repoName)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
	}
	return ""
}

func (svc *Service) resolveProjectHourlyMinute(rec *store.ProjectRecord) int {
	if rec != nil && rec.HourlyMinute != nil && *rec.HourlyMinute >= 0 && *rec.HourlyMinute <= 59 {
		return *rec.HourlyMinute
	}
	repoDir := svc.resolveConfigRepoDir(rec)
	if repoDir != "" && rec != nil {
		projDir := strings.TrimSpace(rec.ConfigProjectDir)
		if projDir == "" {
			projDir = filepath.Join("projects", rec.Name)
		}
		settingsPath := filepath.Join(repoDir, filepath.FromSlash(projDir), "settings.md")
		if raw, err := os.ReadFile(settingsPath); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				if !strings.Contains(line, "毎時の処理") {
					continue
				}
				if m := hourlyMinutePattern.FindStringSubmatch(line); m != nil {
					if n, convErr := strconv.Atoi(m[1]); convErr == nil && n >= 0 && n <= 59 {
						return n
					}
				}
			}
		}
	}
	return DefaultHourlyMinute
}

func hourlyAutomationName(project string) string {
	return fmt.Sprintf("毎時の処理 (%s)", project)
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildHourlyPrecheckCommand(project string) (string, error) {
	bin := resolveOrcaProjectsBinary()
	if bin == "" {
		exe, err := os.Executable()
		if err != nil || strings.TrimSpace(exe) == "" {
			return "", errors.New("cannot resolve orca-projects binary path for hourly precheck")
		}
		bin = exe
	}
	return fmt.Sprintf("%s hourly precheck --project %s", shellSingleQuote(bin), shellSingleQuote(project)), nil
}

func buildHourlyPrompt(rec *store.ProjectRecord, repoDir string) string {
	projTitle := rec.Name
	if strings.TrimSpace(rec.Title) != "" {
		projTitle = strings.TrimSpace(rec.Title)
	}
	projDir := strings.TrimSpace(rec.ConfigProjectDir)
	if projDir == "" {
		projDir = "projects/" + rec.Name
	}
	cfgDir := repoDir
	if cfgDir == "" {
		cfgDir = "$HOME/agent/projects/projects-core-config"
	}
	hourlyMDPath := filepath.Join(cfgDir, filepath.FromSlash(projDir), "hourly.md")
	hasHourlyMD := false
	if st, err := os.Stat(hourlyMDPath); err == nil && st.Mode().IsRegular() {
		hasHourlyMD = true
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Orca プロジェクト「%s」（`%s`）の毎時の処理（skill「hourly-run」相当）の定期実行です。\n", projTitle, rec.Name)
	b.WriteString("非5時台の指示反映（`projects-core2 reflect`）は `--precheck` が自動実行しており、このランは JST 5時台の毎日点検・巡回、または `reflect` 失敗時のみ起動されています。\n\n")
	b.WriteString("次の手順を順番に実行し、最後に1行の要約（および必要な連絡事項のみ）を出力して終えてください。\n")
	fmt.Fprintf(&b, "1. **設定反映の確認**: `~/.local/share/orca-projects/projects/%s/hourly-state.json` を確認し、`last_reflect_error` が空でなければ `projects-core2 reflect --orca-project %s` を実行して結果を確認する。\n", rec.Name, rec.Name)
	fmt.Fprintf(&b, "2. **スレッドの巡回**: `orca-projects` MCP の `thread_list`（`project: %q`）と `tazuna` MCP の `list_thread_states` を照合する。完了済みで閉じ忘れているスレッドや異常停止しているスレッドがあれば確認・整理する。\n", rec.Name)
	fmt.Fprintf(&b, "3. **自動化とエラーの点検**: `orca automations list` で `毎時の処理 (%s)` が有効か確認し、`%s/plugins/thread-conduct/tools/scheduled-checks errors --state \"$HOME/.local/state/projects-core-config/errors/.read\"`（実行ファイルがあるとき）で新規コマンドエラー件数を確認する。\n", rec.Name, cfgDir)
	if hasHourlyMD {
		fmt.Fprintf(&b, "4. **%s固有の毎日の処理**: `%s` を読み、このホスト（`agent-host1`）上で実行可能な項目（サブスクの余り確認 `scheduled-checks subscription-leftover`、受付文書・本番確認など）を実行する（`agent-host-exec remote` / `ssh` ラッパーは通さずローカルコマンドとして実行してよい）。\n", projTitle, hourlyMDPath)
	}
	b.WriteString("5. **結果の返し方**: 1行目を `<M/D HH:MM> JST の回: 反映 <結果> / 巡回 <件数> / 点検 <結果>`（固有処理があるときは続けて ` / <固有処理結果>`）の1行にまとめる。サブスクの余り該当行や `気づき:`・`失敗:` があるときだけ2行目以降に添える。\n")
	return b.String()
}

func (svc *Service) EnsureHourlyAutomation(ctx context.Context, p EnsureHourlyParams) (*HourlyEnsureResult, error) {
	var result *HourlyEnsureResult
	err := svc.Store.WithHourlyLock(p.Project, func() error {
		var err error
		result, err = svc.ensureHourlyAutomation(ctx, p)
		return err
	})
	return result, err
}

func (svc *Service) ensureHourlyAutomation(ctx context.Context, p EnsureHourlyParams) (*HourlyEnsureResult, error) {
	slug, err := store.ValidateProjectSlug(p.Project)
	if err != nil {
		return nil, err
	}
	var rec *store.ProjectRecord
	err = svc.Store.WithLock(func() error {
		proj, gErr := svc.Store.GetProjectUnlocked(slug)
		if gErr != nil {
			return gErr
		}
		changed := false
		if p.Minute != nil {
			if *p.Minute < 0 || *p.Minute > 59 {
				return fmt.Errorf("hourly minute must be 0..59, got %d", *p.Minute)
			}
			m := *p.Minute
			proj.HourlyMinute = &m
			changed = true
		}
		if p.Enabled != nil {
			en := *p.Enabled
			proj.HourlyEnabled = &en
			changed = true
		}
		if changed {
			proj.UpdatedAt = svc.nowRFC3339()
			if sErr := svc.Store.SaveProjectUnlocked(proj); sErr != nil {
				return sErr
			}
		}
		rec = proj
		return nil
	})
	if err != nil {
		return nil, err
	}
	botName := strings.TrimSpace(rec.BotName)
	if botName == "" {
		return nil, fmt.Errorf("project %q has no bot_name configured", slug)
	}

	enabled := true
	if rec.HourlyEnabled != nil {
		enabled = *rec.HourlyEnabled
	}
	minute := svc.resolveProjectHourlyMinute(rec)
	cronExpr := fmt.Sprintf("%d * * * *", minute)
	autoName := hourlyAutomationName(rec.Name)
	precheckCmd, err := buildHourlyPrecheckCommand(rec.Name)
	if err != nil {
		return nil, err
	}
	repoDir := svc.resolveConfigRepoDir(rec)
	prompt := buildHourlyPrompt(rec, repoDir)

	lookOff := false
	if enabled {
		if lErr := svc.Orca.BotLookAroundOff(ctx, botName); lErr == nil {
			lookOff = true
		}
	}

	existingList, err := svc.Orca.AutomationsList(ctx)
	if err != nil {
		return nil, err
	}
	var matchedID string
	for _, a := range existingList {
		if rec.HourlyAutomationID != "" && a.ID == rec.HourlyAutomationID {
			matchedID = a.ID
			break
		}
	}
	if matchedID == "" {
		for _, a := range existingList {
			if a.Name == autoName && (a.BotName == "" || a.BotName == botName) {
				matchedID = a.ID
				break
			}
		}
	}

	spec := orcacli.AutomationSpec{
		Name:      autoName,
		BotName:   botName,
		Trigger:   cronExpr,
		Timezone:  "Asia/Tokyo",
		RunsIn:    "new",
		ResultsTo: "chat",
		Precheck:  precheckCmd,
		Prompt:    prompt,
		Enabled:   enabled,
	}

	action := "updated"
	if matchedID == "" {
		if !enabled {
			return &HourlyEnsureResult{
				Project:        rec.Name,
				BotName:        botName,
				AutomationName: autoName,
				Trigger:        cronExpr,
				Enabled:        false,
				Precheck:       precheckCmd,
				Action:         "disabled",
			}, nil
		}
		newID, cErr := svc.Orca.AutomationCreate(ctx, spec)
		if cErr != nil {
			return nil, cErr
		}
		matchedID = newID
		action = "created"
	} else {
		if eErr := svc.Orca.AutomationEdit(ctx, matchedID, spec); eErr != nil {
			return nil, eErr
		}
		if !enabled {
			action = "disabled"
		}
	}

	if matchedID != "" && matchedID != rec.HourlyAutomationID {
		err = svc.Store.WithLock(func() error {
			latest, gErr := svc.Store.GetProjectUnlocked(slug)
			if gErr != nil {
				return gErr
			}
			latest.HourlyAutomationID = matchedID
			latest.UpdatedAt = svc.nowRFC3339()
			return svc.Store.SaveProjectUnlocked(latest)
		})
		if err != nil {
			return nil, err
		}
	}

	return &HourlyEnsureResult{
		Project:        rec.Name,
		BotName:        botName,
		AutomationID:   matchedID,
		AutomationName: autoName,
		Trigger:        cronExpr,
		Enabled:        enabled,
		Precheck:       precheckCmd,
		LookAroundOff:  lookOff,
		Action:         action,
	}, nil
}

func resolveProjectsCore2Binary() string {
	if env := strings.TrimSpace(os.Getenv("PROJECTS_CORE2_BIN")); isExecutableRegularFile(env) {
		return env
	}
	if home := binding.HomeDir(); home != "" {
		cand := filepath.Join(home, ".local", "bin", "projects-core2")
		if isExecutableRegularFile(cand) {
			return cand
		}
	}
	if p, err := exec.LookPath("projects-core2"); err == nil && isExecutableRegularFile(p) {
		return p
	}
	return ""
}

func runCommandCapture(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	outStr := strings.TrimSpace(stdout.String())
	if err != nil {
		errStr := strings.TrimSpace(stderr.String())
		if errStr != "" {
			return outStr, fmt.Errorf("%s %s: %w (%s)", filepath.Base(bin), strings.Join(args, " "), err, errStr)
		}
		if outStr != "" {
			return outStr, fmt.Errorf("%s %s: %w (%s)", filepath.Base(bin), strings.Join(args, " "), err, outStr)
		}
		return outStr, fmt.Errorf("%s %s: %w", filepath.Base(bin), strings.Join(args, " "), err)
	}
	return outStr, nil
}

// HourlyPrecheck implements the fast Go gate executed every hour by Orca's automation --precheck.
// Outside the 05:xx JST daily window, it fetches origin/main, runs projects-core2 reflect directly in Go
// when instructions/skills changed, and returns ShouldRun=false (CLI exit code 1) so no LLM session starts.
// During the 05:xx JST window (once per day) or when reflect fails, it returns ShouldRun=true (CLI exit code 0).
func (svc *Service) HourlyPrecheck(ctx context.Context, p HourlyPrecheckParams) (*HourlyPrecheckResult, error) {
	var result *HourlyPrecheckResult
	err := svc.Store.WithHourlyLock(p.Project, func() error {
		var err error
		result, err = svc.hourlyPrecheck(ctx, p)
		return err
	})
	return result, err
}

func (svc *Service) hourlyPrecheck(ctx context.Context, p HourlyPrecheckParams) (*HourlyPrecheckResult, error) {
	slug, err := store.ValidateProjectSlug(p.Project)
	if err != nil {
		return nil, err
	}
	proj, err := svc.Store.GetProject(slug)
	if err != nil {
		return nil, err
	}
	nowUTC := svc.Now().UTC()
	nowJST := nowUTC.In(jstZone)
	checkedAtJST := nowJST.Format(time.RFC3339)

	if proj.HourlyEnabled != nil && !*proj.HourlyEnabled {
		return &HourlyPrecheckResult{
			Project:      slug,
			ShouldRun:    false,
			Reason:       "disabled",
			AppliedSHA:   proj.AppliedSHA,
			CheckedAtJST: checkedAtJST,
		}, nil
	}

	var reflectErrText string
	if !p.SkipFetch {
		if repoDir := svc.resolveConfigRepoDir(proj); repoDir != "" {
			if _, statErr := os.Stat(filepath.Join(repoDir, ".git")); statErr == nil {
				fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				if _, e := runGit(fetchCtx, repoDir, "fetch", "--quiet", "origin", "main"); e != nil {
					reflectErrText = e.Error()
				}
				cancel()
			}
		}
	}

	res := &HourlyPrecheckResult{
		Project:      slug,
		AppliedSHA:   proj.AppliedSHA,
		CheckedAtJST: checkedAtJST,
	}

	core2Bin := resolveProjectsCore2Binary()
	if reflectErrText == "" && core2Bin == "" {
		reflectErrText = "projects-core2 not found"
	}
	if reflectErrText == "" {
		unchangedOut, uErr := runCommandCapture(ctx, core2Bin, "instructions-unchanged", "--orca-project", slug)
		if uErr != nil || !strings.HasPrefix(strings.TrimSpace(unchangedOut), "変わりなし") {
			refOut, rErr := runCommandCapture(ctx, core2Bin, "reflect", "--orca-project", slug)
			res.ReflectOutput = refOut
			if rErr != nil {
				reflectErrText = rErr.Error()

			} else {
				res.Reflected = true
				if refreshed, gErr := svc.Store.GetProject(slug); gErr == nil && refreshed != nil {
					res.AppliedSHA = refreshed.AppliedSHA
				}
			}
		}
	}

	res.ReflectError = reflectErrText
	todayJST := nowJST.Format("2006-01-02")
	shouldRun := false
	reason := "no_action_needed"

	err = svc.Store.WithLock(func() error {
		st, gErr := svc.Store.GetHourlyStateUnlocked(slug)
		if gErr != nil {
			return gErr
		}
		st.LastCheckedAt = checkedAtJST
		if res.AppliedSHA != "" {
			st.LastReflectedSHA = res.AppliedSHA
		}
		st.LastReflectError = reflectErrText

		if reflectErrText != "" {
			hour := nowJST.Format("2006-01-02T15")
			shouldRun = p.ForceDaily || st.LastFailureHour != hour
			st.LastFailureHour = hour
			reason = "reflect_error"
			_ = svc.Store.AppendEventUnlocked(store.WatchEvent{
				Timestamp: nowUTC.Format(time.RFC3339),
				Project:   slug,
				Kind:      "hourly_reflect_failed",
				Summary:   reflectErrText,
			})
		} else {
			if res.Reflected {
				_ = svc.Store.AppendEventUnlocked(store.WatchEvent{
					Timestamp: nowUTC.Format(time.RFC3339),
					Project:   slug,
					Kind:      "hourly_reflected",
					Summary:   res.AppliedSHA,
				})
			}
			if p.ForceDaily || (nowJST.Hour() == 5 && st.LastDailyDate != todayJST) {
				st.LastDailyDate = todayJST
				shouldRun = true
				reason = "daily_05_jst"
			}
		}
		st.LastRunReason = reason
		st.UpdatedAt = nowUTC.Format(time.RFC3339)
		return svc.Store.SaveHourlyStateUnlocked(slug, st)
	})
	if err != nil {
		return nil, err
	}

	res.ShouldRun = shouldRun
	res.Reason = reason
	return res, nil
}
