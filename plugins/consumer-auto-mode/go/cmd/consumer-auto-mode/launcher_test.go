package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLauncherFailureNotice(t *testing.T) {
	cache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	dir := setupClaude(t)
	t.Setenv("GOCACHE", strings.TrimSpace(string(cache)))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte("#!/bin/sh\nexit 22\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, event string) string {
		t.Helper()
		cmd := exec.Command("../../../tools/consumer-auto-mode", "hook", event)
		cmd.Stdin = strings.NewReader(`{"permission_mode":"auto","session_id":"test","reason":"denied","tool_name":"Bash","tool_input":{"command":"go test"}}`)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	for _, name := range []string{"failure", "missing", "invalid", "unreadable", "unconfigured"} {
		t.Run(name, func(t *testing.T) {
			state := t.TempDir()
			t.Setenv("XDG_STATE_HOME", state)
			path := filepath.Join(state, "settings.json")
			want := "claude -p: exit status 1"
			switch name {
			case "failure":
				t.Setenv("CASE", "failure")
			case "missing":
				t.Setenv(prefix+"FILE", path)
				want = path + ": no such file or directory"
			case "invalid":
				t.Setenv("CLAUDE_CONFIG_DIR", state)
				writeSettings(t, path, `{"autoMode":`)
				want = path + ": unexpected end of JSON input"
			case "unreadable":
				t.Setenv("CLAUDE_CONFIG_DIR", state)
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				want = path + ": is a directory"
			case "unconfigured":
				t.Setenv("CLAUDE_CONFIG_DIR", state)
				if err := os.MkdirAll(filepath.Join(state, "plugins", "synced"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if got := run(t, "permission-denied"); got != "" {
				t.Fatalf("unexpected retry: %s", got)
			}
			if _, err := os.Stat(filepath.Join(stateDir(), "approvals")); !os.IsNotExist(err) {
				t.Fatal("expected no approvals directory")
			}
			data, err := os.ReadFile(filepath.Join(stateDir(), "decisions.jsonl"))
			if name == "unconfigured" {
				if !os.IsNotExist(err) || run(t, "pre-tool-use") != "" {
					t.Fatal("unexpected activity without settings")
				}
				return
			}
			var entry struct{ Error string }
			if err != nil || json.Unmarshal(data, &entry) != nil || !strings.Contains(entry.Error, want) {
				t.Fatalf("log %s (%v), want %q", data, err, want)
			}
			got := run(t, "pre-tool-use")
			var result struct{ HookSpecificOutput map[string]string }
			if json.Unmarshal([]byte(got), &result) != nil || !strings.Contains(result.HookSpecificOutput["additionalContext"], entry.Error) {
				t.Fatalf("PreToolUse output %q, want %q", got, entry.Error)
			}
		})
	}
}

func TestLauncherWithoutHome(t *testing.T) {
	for _, event := range []string{"permission-denied", "pre-tool-use"} {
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
	run := func(want string) {
		t.Helper()
		out, err := exec.Command("../../../tools/consumer-auto-mode", "hook", "permission-denied").Output()
		if err != nil || string(out) != want {
			t.Errorf("stdout %q, want %q, err %v", out, want, err)
		}
	}
	t.Setenv("BUILD", "fail")
	cfg := filepath.Join(dir, "config")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	run("")
	if _, err := os.Stat(filepath.Join(dir, "attempts")); !os.IsNotExist(err) {
		t.Error("download without settings")
	}
	writeSettings(t, filepath.Join(cfg, "plugins/synced/.account/example~g2/consumer-auto-mode/settings.json"), `{"autoMode":{"allow":["test"]}}`)
	run("")
	run("")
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
	run("{}\n")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	run("{}\n")
}
