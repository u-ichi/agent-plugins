package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicarIntent(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    bool
	}{
		{`"PUBLISH して"`, true},
		{`[{"text":"共有して"}]`, true},
		{`[{"text":"deploy"},{"text":"して"}]`, false},
	} {
		got, err := hasPublicarIntent(json.RawMessage(tc.content))
		if err != nil || got != tc.want {
			t.Errorf("hasPublicarIntent(%s) = %v, %v; want %v", tc.content, got, err, tc.want)
		}
	}
}

func TestLogDriftKeepsLastMiBBeforeAppend(t *testing.T) {
	const oneMiB = 1 << 20
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	dir := filepath.Join(tmp, "claude-publicar-chain-guard")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "drift.log")
	retained := strings.Repeat("x", oneMiB-1) + "\n"
	if err := os.WriteFile(path, []byte("discard this line\n"+retained), 0600); err != nil {
		t.Fatal(err)
	}

	logDrift("test-session", "missing prompt_id or transcript_path")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := strings.CutPrefix(string(data), retained)
	if !ok {
		t.Fatalf("expected log to start with the last %d bytes of the original log", oneMiB)
	}
	if !strings.HasSuffix(entry, "\ttest-session\tmissing prompt_id or transcript_path\n") ||
		strings.Count(entry, "\n") != 1 {
		t.Fatalf("expected one new drift entry after the retained 1 MiB, got %q", entry)
	}
}

func TestPreviousSkillWithoutIntent(t *testing.T) {
	var records []transcriptRecord
	err := json.Unmarshal([]byte(`[
		{"uuid":"older","message":{"role":"assistant","content":[
			{"type":"tool_use","name":"Skill","input":{"skill":"older:skill"}}
		]}},
		{"uuid":"linked","message":{"role":"assistant","content":[
			{"type":"tool_use","name":"Skill","input":{"skill":"linked:first"}},
			{"type":"tool_use","name":"Skill","input":{"skill":"linked:last"}},
			{"type":"tool_use","name":"Skill","input":{"skill":"publicar-deploy"}}
		]}},
		{"uuid":"unrelated","message":{"role":"assistant","content":[
			{"type":"tool_use","name":"Skill","input":{"skill":"unrelated:newest"}}
		]}},
		{"promptId":"other","sourceToolAssistantUUID":"unrelated"},
		{"promptId":"current","sourceToolAssistantUUID":"linked"},
		{"promptId":"current","sourceToolAssistantUUID":"older"}
	]`), &records)
	if err != nil {
		t.Fatal(err)
	}

	got, err := previousSkillWithoutIntent(records, "current", "publicar-deploy")
	if err != nil || got != "linked:last" {
		t.Fatalf("previous skill = %q, %v; want linked:last", got, err)
	}
}
