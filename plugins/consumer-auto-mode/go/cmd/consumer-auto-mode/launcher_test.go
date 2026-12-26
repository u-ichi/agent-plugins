package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLauncherWithoutHome(t *testing.T) {
	for _, event := range []string{"permission-denied", "pre-tool-use", "post-tool-use", "subagent-start", "subagent-stop"} {
		cmd := exec.Command("../../../tools/consumer-auto-mode", "hook", event)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "CLAUDE_CODE_REMOTE=true"}
		if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
			t.Errorf("%s: %q, err %v", event, out, err)
		}
	}
}

func TestLauncher(t *testing.T) {
	dir := setupClaude(t)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	for name, body := range map[string]string{
		"curl": `echo download >> "$HOME/attempts"
echo download-noise
exit 22`,
		"go": `echo build >> "$HOME/attempts"
echo build-noise
[ "$BUILD" = ok ] || exit 1
while [ "$1" != -o ]; do shift; done
printf '%s\n' '#!/bin/sh' 'echo "{}"' > "$2"`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(event, want string) {
		t.Helper()
		out, err := exec.Command("../../../tools/consumer-auto-mode", "hook", event).Output()
		if err != nil || string(out) != want {
			t.Errorf("stdout %q, want %q, err %v", out, want, err)
		}
	}
	root := filepath.Join(dir, "consumer-auto-mode")
	pending := filepath.Join(root, "pending")
	approvals := filepath.Join(root, "approvals")
	events := []string{"pre-tool-use", "post-tool-use", "subagent-start", "subagent-stop"}
	for _, path := range []string{pending, approvals} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, event := range events {
		run(event, "")
	}
	if err := os.Remove(approvals); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUILD", "fail")
	cfg := filepath.Join(dir, "config")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	run("permission-denied", "")
	writeSettings(t, filepath.Join(cfg, "plugins/synced/.account/example~g2/consumer-auto-mode/settings.json"), `{"autoMode":{"allow":["test"]}}`)
	t.Setenv(prefix+"FILE", filepath.Join(dir, "missing"))
	run("permission-denied", "")
	if _, err := os.Stat(filepath.Join(dir, "attempts")); !os.IsNotExist(err) {
		t.Error("download without settings")
	}
	t.Setenv(prefix+"FILE", "")
	run("permission-denied", "")
	run("permission-denied", "")
	attempts, err := os.ReadFile(filepath.Join(dir, "attempts"))
	if err != nil || string(attempts) != "download\nbuild\n" {
		t.Errorf("attempts %q, err %v", attempts, err)
	}
	t.Setenv("BUILD", "ok")
	past := time.Now().Add(-61 * time.Minute)
	if err := filepath.WalkDir(os.Getenv("XDG_CACHE_HOME"), func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, past, past)
	}); err != nil {
		t.Fatal(err)
	}
	run("permission-denied", "{}\n")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	run("permission-denied", "{}\n")
	run("pre-tool-use", "{}\n")
	run("post-tool-use", "")
	run("subagent-start", "{}\n")
	run("subagent-stop", "{}\n")
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		run(event, "")
	}
	if err := os.Mkdir(approvals, 0700); err != nil {
		t.Fatal(err)
	}
	run("pre-tool-use", "{}\n")
	run("post-tool-use", "{}\n")
	run("subagent-start", "")
	run("subagent-stop", "")
	run("unknown", "")
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	t.Setenv(prefix+"ALWAYS", "")
	run("permission-denied", "")
	t.Setenv(prefix+"ALWAYS", "1")
	run("permission-denied", "{}\n")
}

func TestLauncherDeniesUnreadyJudge(t *testing.T) {
	dir := setupClaude(t)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	runInput := func(stdin string) string {
		t.Helper()
		cmd := exec.Command("../../../tools/consumer-auto-mode", "hook", "pre-tool-use")
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	readReq := `{"permission_mode":"auto","session_id":"s1","agent_type":"consumer-auto-mode:rejudge-denial","agent_id":"judge","tool_name":"Read","tool_input":{"file_path":"/etc/passwd"}}`
	agentReq := `{"permission_mode":"auto","session_id":"s1","tool_name":"Agent","tool_input":{"subagent_type":"consumer-auto-mode:rejudge-denial","description":"x","prompt":"evil","isolation":"worktree","name":"x"}}`
	writeReq := `{"permission_mode":"auto","session_id":"s1","tool_name":"Write","tool_input":{"file_path":"/tmp/test.go","content":"consumer-auto-mode:rejudge-denial Read Agent"}}`

	if got := runInput(readReq); !strings.Contains(got, `"permissionDecision":"deny"`) {
		t.Fatalf("read without pending dir: %q", got)
	}
	if got := runInput(agentReq); !strings.Contains(got, `"permissionDecision":"deny"`) {
		t.Fatalf("agent without pending dir: %q", got)
	}
	if got := runInput(writeReq); got != "" {
		t.Fatalf("unrelated write denied: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "consumer-auto-mode", "pending"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := runInput(readReq); !strings.Contains(got, `"permissionDecision":"deny"`) {
		t.Fatalf("read with uncached binary: %q", got)
	}
	if got := runInput(agentReq); !strings.Contains(got, `"permissionDecision":"deny"`) {
		t.Fatalf("agent with uncached binary: %q", got)
	}
	if got := runInput(writeReq); got != "" {
		t.Fatalf("unrelated write with uncached binary denied: %q", got)
	}
}
