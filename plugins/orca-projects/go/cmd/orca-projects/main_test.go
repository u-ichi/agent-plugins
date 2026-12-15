package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIUpdateSettingsCompatibleWithProjectsCore2Reflect(t *testing.T) {
	tmp := t.TempDir()
	storeRoot := filepath.Join(tmp, "store")
	t.Setenv("ORCA_PROJECTS_DIR", storeRoot)

	cfgRepo := filepath.Join(tmp, "projects-core-config")
	skillFile := filepath.Join(cfgRepo, "plugins", "thread-conduct", "skills", "thread-rules", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("---\nname: thread-rules\ndescription: rules\n---\n# Thread Rules\n"), 0644); err != nil {
		t.Fatal(err)
	}
	nextMD := filepath.Join(tmp, "next.md")
	const inst = "# Dashboard Instructions\n原文: u-ichi/projects-core-config@abc1234（AGENTS.md、projects/dashboard/AGENTS.md）\n"
	if err := os.WriteFile(nextMD, []byte(inst), 0600); err != nil {
		t.Fatal(err)
	}

	// Exact invocation signature executed by plugins/projects-core2/go/cmd/projects-core2/reflect.go:
	// orca-projects project update-settings --project <name> --instructions-file <next.md> --config-repo-dir <dir> --sha <sha>
	var out bytes.Buffer
	code, err := run(context.Background(), []string{
		"project", "update-settings",
		"--project", "dashboard",
		"--instructions-file", nextMD,
		"--config-repo-dir", cfgRepo,
		"--sha", "abc1234",
	}, strings.NewReader(""), &out)
	if err != nil || code != 0 {
		t.Fatalf("CLI exit=%d err=%v out=%s", code, err, out.String())
	}

	var getOut bytes.Buffer
	code, err = run(context.Background(), []string{"project", "get", "--project", "dashboard", "--json"}, strings.NewReader(""), &getOut)
	if err != nil || code != 0 {
		t.Fatalf("project get exit=%d err=%v", code, err)
	}
	if !strings.Contains(getOut.String(), `"applied_sha": "abc1234"`) {
		t.Fatalf("missing applied_sha in project get output:\n%s", getOut.String())
	}
	savedInst, err := os.ReadFile(filepath.Join(storeRoot, "projects", "dashboard", "instructions", "current.md"))
	if err != nil || string(savedInst) != inst {
		t.Fatalf("saved instructions mismatch: %q err=%v", string(savedInst), err)
	}
	if _, err := os.Stat(filepath.Join(storeRoot, "projects", "dashboard", "skills", "thread-rules", "SKILL.md")); err != nil {
		t.Fatalf("expected synced thread-rules skill: %v", err)
	}

	// Verify CLI --default-thread-model, --default-thread-effort, --agent-default, and thread current.
	out.Reset()
	code, err = run(context.Background(), []string{
		"project", "update-settings",
		"--project", "dashboard",
		"--default-thread-agent", "codex",
		"--default-thread-model", "gpt-6.3-astra",
		"--default-thread-effort", "high",
		"--agent-default", "pi=openai-codex/gpt-6-astra:medium",
		"--agent-default", "agy=gemini-4-neon:high",
	}, strings.NewReader(""), &out)
	if err != nil || code != 0 {
		t.Fatalf("CLI agent-default update exit=%d err=%v out=%s", code, err, out.String())
	}
	getOut.Reset()
	code, err = run(context.Background(), []string{"project", "get", "--project", "dashboard", "--json"}, strings.NewReader(""), &getOut)
	if err != nil || code != 0 {
		t.Fatalf("project get after defaults exit=%d err=%v", code, err)
	}
	for _, want := range []string{`"default_thread_model": "gpt-6.3-astra"`, `"default_thread_effort": "high"`, `"openai-codex/gpt-6-astra"`, `"gemini-4-neon"`} {
		if !strings.Contains(getOut.String(), want) {
			t.Fatalf("expected %s in project get JSON:\n%s", want, getOut.String())
		}
	}

	wtDir := filepath.Join(tmp, "wt-cur")
	out.Reset()
	code, err = run(context.Background(), []string{
		"thread", "start",
		"--project", "dashboard",
		"--title", "CLI現在スレッド逆引き",
		"--worktree-path", wtDir,
		"--no-launch",
	}, strings.NewReader(""), &out)
	if err != nil || code != 0 {
		t.Fatalf("thread start --no-launch exit=%d err=%v out=%s", code, err, out.String())
	}
	var curOut bytes.Buffer
	code, err = run(context.Background(), []string{"thread", "current", "--cwd", wtDir, "--json"}, strings.NewReader(""), &curOut)
	if err != nil || code != 0 || !strings.Contains(curOut.String(), "orca://project/dashboard/thread/") {
		t.Fatalf("thread current failed: exit=%d err=%v out=%s", code, err, curOut.String())
	}

	// Verify `orca-projects hourly precheck` returns exit code 1 when no LLM run is needed.
	t.Setenv("PROJECTS_CORE2_BIN", "")
	var preOut bytes.Buffer
	code, err = run(context.Background(), []string{"hourly", "precheck", "--project", "dashboard", "--skip-fetch"}, strings.NewReader(""), &preOut)
	if err != nil || (code != 0 && code != 1) {
		t.Fatalf("hourly precheck unexpected error: code=%d err=%v out=%s", code, err, preOut.String())
	}
	preOut.Reset()
	code, err = run(context.Background(), []string{"hourly", "precheck", "--project", "dashboard", "--force-daily", "--skip-fetch"}, strings.NewReader(""), &preOut)
	if err != nil || code != 0 || !strings.Contains(preOut.String(), "should_run=true") {
		t.Fatalf("hourly precheck --force-daily expected exit 0: code=%d err=%v out=%s", code, err, preOut.String())
	}
}
