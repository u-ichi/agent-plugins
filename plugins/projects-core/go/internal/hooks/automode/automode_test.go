package automode_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func buildPrtool(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "prtool")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../../cmd/prtool")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build prtool: %v\n%s", err, out)
	}
	return binary
}

type object = map[string]any

func encode(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	must(t, err)
	return string(data)
}

func decode(t *testing.T, data string) object {
	t.Helper()
	var result object
	must(t, json.Unmarshal([]byte(data), &result))
	return result
}

func run(t *testing.T, binary, input string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"hook", "auto-mode"}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return string(out), stderr.String(), 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("run auto-mode: %v", err)
	}
	return string(out), stderr.String(), exit.ExitCode()
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return string(data)
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(data), 0o644))
}

func TestAutoMode(t *testing.T) {
	binary := buildPrtool(t)
	root, err := filepath.Abs("../../../..")
	must(t, err)
	allow := decode(t, readFile(t, filepath.Join(root, "hooks", "auto_mode_allow.json")))["allow"]
	runHook := func(t *testing.T, home string, expectError bool) {
		t.Helper()
		out, stderr, code := run(t, binary, `{"hook_event_name":"UserPromptSubmit"}`, []string{"HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root})
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		equal(t, out, "")
		if expectError {
			equal(t, strings.HasPrefix(stderr, "auto_mode.py: "), true)
			equal(t, len(strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")), 1)
		} else {
			equal(t, stderr, "")
		}
	}
	settingsPath := func(home string) string { return filepath.Join(home, ".claude", "settings.json") }
	readSettings := func(t *testing.T, home string) object {
		t.Helper()
		return decode(t, readFile(t, settingsPath(home)))
	}
	checkSettings := func(t *testing.T, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("settings = %#v, want %#v", got, want)
		}
	}

	t.Run("creates_missing_settings", func(t *testing.T) {
		home := t.TempDir()
		runHook(t, home, false)
		checkSettings(t, readSettings(t, home)["autoMode"].(object)["allow"], allow)
	})
	t.Run("preserves_other_settings_when_updating_allow", func(t *testing.T) {
		home := t.TempDir()
		auto := object{"environment": "cloud", "allow": []string{"old rule"}}
		settings := object{"model": "example", "autoMode": auto}
		writeFile(t, settingsPath(home), encode(t, settings))
		runHook(t, home, false)
		auto["allow"] = allow
		checkSettings(t, readSettings(t, home), settings)
	})
	t.Run("does_not_rewrite_matching_allow", func(t *testing.T) {
		home := t.TempDir()
		path := settingsPath(home)
		writeFile(t, path, encode(t, object{"autoMode": object{"allow": allow}}))
		oldTime := time.Unix(1_000_000_000, 0)
		must(t, os.Chtimes(path, oldTime, oldTime))
		before, err := os.Stat(path)
		must(t, err)
		runHook(t, home, false)
		after, err := os.Stat(path)
		must(t, err)
		equal(t, after.ModTime(), before.ModTime())
	})
	t.Run("leaves_unreadable_settings_unchanged", func(t *testing.T) {
		for _, content := range []string{"{", "\xff\xfe\x00", "[]", `{"autoMode": []}`} {
			t.Run(fmt.Sprintf("content=%q", content), func(t *testing.T) {
				home := t.TempDir()
				path := settingsPath(home)
				writeFile(t, path, content)
				runHook(t, home, true)
				equal(t, readFile(t, path), content)
			})
		}
	})
	t.Run("keeps_other_settings_of_bom_prefixed_file", func(t *testing.T) {
		home := t.TempDir()
		writeFile(t, settingsPath(home), "\xef\xbb\xbf"+`{"model":"keep"}`)
		runHook(t, home, false)
		checkSettings(t, readSettings(t, home), object{"model": "keep", "autoMode": object{"allow": allow}})
	})
	t.Run("keeps_permission_bits_of_existing_settings", func(t *testing.T) {
		home := t.TempDir()
		path := settingsPath(home)
		writeFile(t, path, `{"autoMode": {"allow": ["old rule"]}}`)
		must(t, os.Chmod(path, 0o644))
		runHook(t, home, false)
		checkSettings(t, readSettings(t, home)["autoMode"].(object)["allow"], allow)
		info, err := os.Stat(path)
		must(t, err)
		equal(t, info.Mode().Perm(), os.FileMode(0o644))
	})
	t.Run("configured_command_runs_only_in_cloud_projects_session", func(t *testing.T) {
		groups := decode(t, readFile(t, filepath.Join(root, "hooks", "hooks.json")))["hooks"].(object)["UserPromptSubmit"].([]any)
		const launcher = `"${CLAUDE_PLUGIN_ROOT}/tools/prtool" hook auto-mode`
		var commands []string
		for _, group := range groups {
			for _, hook := range group.(object)["hooks"].([]any) {
				command := hook.(object)["command"].(string)
				if strings.Contains(command, launcher) {
					commands = append(commands, command)
				}
			}
		}
		if len(commands) != 1 {
			t.Fatalf("found %d auto-mode commands, want 1", len(commands))
		}
		command := strings.Replace(commands[0], launcher, `"$TEST_PRTOOL" hook auto-mode`, 1)
		for _, tc := range []struct {
			name, projects, remote string
			created                bool
		}{
			{"neither", "", "", false},
			{"projects_only", "1", "", false},
			{"remote_only", "", "true", false},
			{"both", "1", "true", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				home := t.TempDir()
				cmd := exec.CommandContext(t.Context(), "sh", "-c", command)
				cmd.Stdin = strings.NewReader("{}")
				cmd.Env = append(os.Environ(), "HOME="+home, "CLAUDE_PLUGIN_ROOT="+root, "TEST_PRTOOL="+binary,
					"CLAUDE_CODE_PROJECTS_SESSION="+tc.projects, "CLAUDE_CODE_REMOTE="+tc.remote)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("run registered command: %v\n%s", err, out)
				}
				_, err := os.Stat(settingsPath(home))
				if !tc.created {
					equal(t, errors.Is(err, os.ErrNotExist), true)
				} else {
					must(t, err)
				}
			})
		}
	})
}
