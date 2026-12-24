package instructionrefresh

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnchangedReadKeepsExistingFileOrder(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("INSTRUCTION_REFRESH_STATE_DIR", home)
	t.Setenv("CLAUDE_CODE_PROJECTS_SESSION", "")

	first := filepath.Join(home, ".claude", "plugins", "first.md")
	second := filepath.Join(home, ".claude", "plugins", "second.md")
	// SHA-256 of "first", in the state format written by the Python hook.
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

	// Simulate an already-running coordinator session whose state already has recovered_reads: true
	// and recorded the Skill call without live_skills.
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
			"prompt":          "状況教えて",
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
	if !strings.Contains(first, "coordinator-rules") || !strings.Contains(first, "Skill") || !strings.Contains(first, newSkill) || strings.Contains(first, "新本文") {
		t.Fatalf("expected one-line skill update notice without full body, got %q", first)
	}
	if second := runHook("UserPromptSubmit"); second != "" {
		t.Fatalf("expected no duplicate injection, got %q", second)
	}
}
