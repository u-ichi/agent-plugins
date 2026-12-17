package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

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
	writeSettings(t, filepath.Join(cfg, "plugins/synced/.account/example~g2/consumer-auto-mode/settings.json"), `{"autoMode":{"allow":["test"]}}`)
	t.Setenv(prefix+"FILE", filepath.Join(dir, "missing"))
	run("")
	if _, err := os.Stat(filepath.Join(dir, "attempts")); !os.IsNotExist(err) {
		t.Error("download without settings")
	}
	t.Setenv(prefix+"FILE", "")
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
