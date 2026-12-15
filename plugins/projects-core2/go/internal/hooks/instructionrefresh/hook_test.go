package instructionrefresh

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"projectscore2/internal/binding"
)

func TestUnchangedReadKeepsExistingFileOrder(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("INSTRUCTION_REFRESH_STATE_DIR", home)
	t.Setenv("CLAUDE_CODE_PROJECTS_SESSION", "")
	t.Setenv("ORCA_PROJECTS_DIR", filepath.Join(home, "orca-projects"))

	first := filepath.Join(home, ".claude", "plugins", "first.md")
	second := filepath.Join(home, ".claude", "plugins", "second.md")
	const version = "a7937b64b8caa58f03721bb6bacf5c78cb235febe0e70b1b84cd99541461a08e"
	snapshot := fmt.Sprintf(`{"files": {%q: %q, %q: true}, "before": {}, "after": {}, "skill_bases": []}`,
		first, version, second)
	path := filepath.Join(home, "session.json")
	if err := os.WriteFile(path, []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}
	event, err := json.Marshal(map[string]any{
		"session_id": "session", "hook_event_name": "PostToolUse", "tool_name": "Read",
		"tool_input":    map[string]string{"file_path": first},
		"tool_response": map[string]any{"file": map[string]string{"content": "first"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if code := Run(nil, bytes.NewReader(event), &output); code != 0 || output.Len() != 0 {
		t.Fatalf("Run returned %d and output %q", code, &output)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != snapshot {
		t.Fatalf("unchanged read rewrote existing state: %s", got)
	}
}

func TestLiveUpdateRecoversIsMetaSkillEvenAfterRecoveredReads(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("INSTRUCTION_REFRESH_STATE_DIR", home)
	t.Setenv("CLAUDE_CODE_PROJECTS_SESSION", "1")
	t.Setenv("ORCA_PROJECTS_DIR", filepath.Join(home, "orca-projects"))

	account := filepath.Join(home, ".claude", "plugins", "synced", "main")
	oldSkill := filepath.Join(account, "thread-conduct", "skills", "coordinator-rules", "SKILL.md")
	newSkill := filepath.Join(account, "thread-conduct~g2", "skills", "coordinator-rules", "SKILL.md")
	for path, content := range map[string]string{
		oldSkill:                             "---\nname: coordinator-rules\n---\n# ルール\n旧本文\n",
		newSkill:                             "---\nname: coordinator-rules\n---\n# ルール\n新本文\n",
		filepath.Join(account, "manifest.json"): `{"plugins":[{"name":"thread-conduct","version":"2.0","generation":2}]}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	transcriptPath := filepath.Join(home, "transcript.jsonl")
	rows := []map[string]any{
		{
			"type": "assistant",
			"message": map[string]any{"content": []map[string]any{
				{"type": "tool_use", "id": "sk1", "name": "Skill", "input": map[string]string{"skill": "coordinator-rules"}},
			}},
		},
		{
			"type": "user",
			"message": map[string]any{"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": "sk1", "content": "Launching skill: coordinator-rules"},
			}},
			"toolUseResult": map[string]any{"success": true, "commandName": "coordinator-rules"},
		},
		{
			"type":   "user",
			"isMeta": true,
			"message": map[string]any{
				"content": fmt.Sprintf("Base directory for this skill: %s\n\n# ルール\n旧本文\n", filepath.Dir(oldSkill)),
			},
		},
	}
	var transcriptBuf bytes.Buffer
	for _, row := range rows {
		line, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		transcriptBuf.Write(line)
		transcriptBuf.WriteByte('\n')
	}
	if err := os.WriteFile(transcriptPath, transcriptBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	stateSnapshot := `{"files":{},"before":{},"after":{"coordinator-rules":null},"skill_bases":[],"recovered_reads":true}`
	if err := os.WriteFile(filepath.Join(home, "session.json"), []byte(stateSnapshot), 0600); err != nil {
		t.Fatal(err)
	}

	runHook := func(hook string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"session_id":      "session",
			"hook_event_name": hook,
			"transcript_path": transcriptPath,
			"cwd":             home,
			"prompt":          "状況を教えて",
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if code := Run(nil, bytes.NewReader(payload), &out); code != 0 {
			t.Fatalf("Run returned %d", code)
		}
		if out.Len() == 0 {
			return ""
		}
		var parsed struct {
			Output hookContext `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		return parsed.Output.Text
	}

	first := runHook("UserPromptSubmit")
	if !strings.Contains(first, "新本文") || !strings.Contains(first, newSkill) {
		t.Fatalf("expected updated skill injection, got %q", first)
	}
	if second := runHook("UserPromptSubmit"); second != "" {
		t.Fatalf("expected no duplicate injection, got %q", second)
	}
}

func TestLocalWorktreeBindingInitialLiveAndCompact(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("INSTRUCTION_REFRESH_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("CLAUDE_CODE_PROJECTS_SESSION", "")
	t.Setenv("ORCA_PROJECTS_DIR", filepath.Join(home, "orca-projects"))

	worktree := filepath.Join(home, "repo", ".claude", "worktrees", "worker-1")
	subDir := filepath.Join(worktree, "pkg", "sub")
	skillsRoot := filepath.Join(home, "orca-projects", "projects", "alpha", "skills")
	skillFile := filepath.Join(skillsRoot, "thread-rules", "SKILL.md")
	instFile := filepath.Join(home, "orca-projects", "projects", "alpha", "config-sync", "current.md")

	for _, dir := range []string{subDir, filepath.Dir(skillFile), filepath.Dir(instFile)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	v1 := "プロジェクトルール第1世代\n原文: example-org/project-settings@1111111（AGENTS.md）"
	if err := os.WriteFile(instFile, []byte(v1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("# thread-rules\n初期のスキル本文\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := binding.Save(worktree, instFile, skillsRoot, "alpha"); err != nil {
		t.Fatal(err)
	}

	callHook := func(args []string, event map[string]any) string {
		t.Helper()
		payload, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if code := Run(args, bytes.NewReader(payload), &out); code != 0 {
			t.Fatalf("Run(%v) returned %d", args, code)
		}
		if out.Len() == 0 {
			return ""
		}
		var parsed struct {
			Output hookContext `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		return parsed.Output.Text
	}

	transcriptPath := filepath.Join(home, "codex-transcript.jsonl")
	baseEvent := func(hook string) map[string]any {
		return map[string]any{
			"session_id":      "codex-session-1",
			"hook_event_name": hook,
			"transcript_path": transcriptPath,
			"cwd":             subDir,
		}
	}

	// 1. Initial SessionStart from nested subdirectory injects full project instructions once.
	initText := callHook(nil, baseEvent("SessionStart"))
	if !strings.Contains(initText, "プロジェクト指示の全文です。") || !strings.Contains(initText, v1) {
		t.Fatalf("expected initial instructions, got %q", initText)
	}
	// Duplicate SessionStart or UserPromptSubmit without change produces nothing.
	if dup := callHook(nil, baseEvent("SessionStart")); dup != "" {
		t.Fatalf("expected empty on duplicate SessionStart, got %q", dup)
	}
	promptEvent := baseEvent("UserPromptSubmit")
	promptEvent["prompt"] = "作業を始めて"
	if dup := callHook(nil, promptEvent); dup != "" {
		t.Fatalf("expected empty on unchanged UserPromptSubmit, got %q", dup)
	}

	// 2. Updating current.md triggers live re-injection on next prompt.
	v2 := "プロジェクトルール第2世代\n原文: example-org/project-settings@2222222（AGENTS.md）"
	if err := os.WriteFile(instFile, []byte(v2), 0600); err != nil {
		t.Fatal(err)
	}
	updatedInst := callHook(nil, promptEvent)
	if !strings.Contains(updatedInst, "プロジェクト指示が更新された") || !strings.Contains(updatedInst, v2) {
		t.Fatalf("expected updated instructions, got %q", updatedInst)
	}
	if dup := callHook(nil, promptEvent); dup != "" {
		t.Fatalf("expected no duplicate instruction update, got %q", dup)
	}

	// 3. Whole Read of a Markdown file under bound skills_root is tracked for live updates.
	readPost := baseEvent("PostToolUse")
	readPost["tool_name"] = "Read"
	readPost["tool_input"] = map[string]any{"file_path": skillFile}
	readPost["tool_response"] = map[string]any{
		"file": map[string]any{"startLine": 1, "numLines": 2, "totalLines": 2, "content": "# thread-rules\n初期のスキル本文\n"},
	}
	if out := callHook(nil, readPost); out != "" {
		t.Fatalf("unexpected output on PostToolUse Read: %q", out)
	}
	if err := os.WriteFile(skillFile, []byte("# thread-rules\n更新後のスキル本文\n"), 0600); err != nil {
		t.Fatal(err)
	}
	preBash := baseEvent("PreToolUse")
	preBash["tool_name"] = "Bash"
	preBash["tool_input"] = map[string]any{"command": "pwd"}
	updatedSkill := callHook(nil, preBash)
	if !strings.Contains(updatedSkill, "更新後のスキル本文") || !strings.Contains(updatedSkill, skillFile) {
		t.Fatalf("expected updated local skill markdown, got %q", updatedSkill)
	}
	if dup := callHook(nil, preBash); dup != "" {
		t.Fatalf("expected no duplicate skill update, got %q", dup)
	}

	// 4. Compact SessionStart restores latest bound current.md even without <project-instructions> in transcript.
	compactEvent := baseEvent("SessionStart")
	compactEvent["source"] = "compact"
	if nonCompactGroup := callHook(nil, compactEvent); nonCompactGroup != "" {
		t.Fatalf("unmatched SessionStart group must stay silent on compact, got %q", nonCompactGroup)
	}
	part1 := callHook([]string{"1"}, compactEvent)
	part2 := callHook([]string{"2"}, compactEvent)
	if !strings.Contains(part1, v2) || part2 != "" {
		t.Fatalf("expected compact part1 to restore v2 (%q), part2=%q", part1, part2)
	}
}

func TestAntigravityPreInvocationHook(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("INSTRUCTION_REFRESH_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("CLAUDE_CODE_PROJECTS_SESSION", "")
	t.Setenv("ORCA_PROJECTS_DIR", filepath.Join(home, "orca-projects"))

	unboundDir := filepath.Join(home, "unrelated")
	boundDir := filepath.Join(home, "repo", "wt")
	instFile := filepath.Join(home, "orca-projects", "projects", "beta", "config-sync", "current.md")
	for _, dir := range []string{unboundDir, boundDir, filepath.Dir(instFile)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	v1 := "初期指示テキスト\n原文: example-org/project-settings@aaaaaaa（AGENTS.md）"
	if err := os.WriteFile(instFile, []byte(v1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := binding.Save(boundDir, instFile, "", "beta"); err != nil {
		t.Fatal(err)
	}

	callAgy := func(sessionID, cwd string) (string, map[string]any) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"sessionId":       sessionID,
			"hook_event_name": "PreInvocation",
			"invocationNum":   1,
			"cwd":             cwd,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if code := Run(nil, bytes.NewReader(payload), &out); code != 0 {
			t.Fatalf("Run returned %d", code)
		}
		if out.Len() == 0 {
			return "", nil
		}
		var raw map[string]any
		if err := json.Unmarshal(out.Bytes(), &raw); err != nil {
			t.Fatalf("invalid json %q: %v", out.String(), err)
		}
		if len(raw) == 0 {
			return "", raw
		}
		if len(raw) != 2 {
			t.Fatalf("unexpected top-level keys in protojson output: %v", raw)
		}
		var typed agyPreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &typed); err != nil {
			t.Fatal(err)
		}
		if len(typed.InjectSteps) != 1 {
			t.Fatalf("expected 1 injectStep, got %d", len(typed.InjectSteps))
		}
		return typed.InjectSteps[0].SystemMessage.SystemMessage, raw
	}

	// Unbound CWD fails open with empty stdout.
	if msg, _ := callAgy("agy-unbound", unboundDir); msg != "" {
		t.Fatalf("expected empty output for unbound dir, got %q", msg)
	}

	// Bound CWD injects initial instructions once, then stays silent until revision changes.
	msg1, _ := callAgy("agy-1", boundDir)
	if !strings.Contains(msg1, v1) {
		t.Fatalf("expected initial agy injection, got %q", msg1)
	}
	if msg2, _ := callAgy("agy-1", boundDir); msg2 != "" {
		t.Fatalf("expected no duplicate agy injection, got %q", msg2)
	}

	v2 := "更新後指示テキスト\n原文: example-org/project-settings@bbbbbbb（AGENTS.md）"
	if err := os.WriteFile(instFile, []byte(v2), 0600); err != nil {
		t.Fatal(err)
	}
	msg3, _ := callAgy("agy-1", boundDir)
	if !strings.Contains(msg3, "プロジェクト指示が更新された") || !strings.Contains(msg3, v2) {
		t.Fatalf("expected updated agy injection, got %q", msg3)
	}

	// When ORCA_INITIAL_INSTRUCTIONS_REVISION matches current revision, first turn skips duplicate injection.
	t.Setenv("ORCA_INITIAL_INSTRUCTIONS_REVISION", "example-org/project-settings@bbbbbbb")
	if msgInitSkip, _ := callAgy("agy-preseeded", boundDir); msgInitSkip != "" {
		t.Fatalf("expected initial skip when preseeded, got %q", msgInitSkip)
	}
	v3 := "第3世代指示テキスト\n原文: example-org/project-settings@ccccccc（AGENTS.md）"
	if err := os.WriteFile(instFile, []byte(v3), 0600); err != nil {
		t.Fatal(err)
	}
	msgAfterSkip, _ := callAgy("agy-preseeded", boundDir)
	if !strings.Contains(msgAfterSkip, v3) {
		t.Fatalf("expected update after preseeded initial skip, got %q", msgAfterSkip)
	}
}
