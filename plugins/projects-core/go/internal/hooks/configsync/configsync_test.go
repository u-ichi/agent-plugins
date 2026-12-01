package configsync_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"hook", "config-sync"}, args...)...)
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
		t.Fatalf("run config-sync: %v", err)
	}
	return string(out), stderr.String(), exit.ExitCode()
}

func spec(t *testing.T, stdout string) object {
	t.Helper()
	if stdout == "" {
		return nil
	}
	out, ok := decode(t, stdout)["hookSpecificOutput"].(object)
	if !ok {
		t.Fatalf("missing hookSpecificOutput in %s", stdout)
	}
	return out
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

func contains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%q does not contain %q", got, want)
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

func TestConfigSync(t *testing.T) {
	binary := buildPrtool(t)
	const text = "## 目指すこと\n\n本文\n原文: u-ichi/claude-projects-config@771dc86（common.md）\n"
	setup := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "next.md"), text)
		writeFile(t, filepath.Join(dir, "applied-sha"), "7439e2d")
		return dir
	}
	call := func(t *testing.T, dir, instructions string) object {
		t.Helper()
		event := object{
			"tool_name":  "mcp__hearthbot__update_project_settings",
			"tool_input": object{"instructions": instructions},
		}
		stdout, stderr, code := run(t, binary, encode(t, event), []string{"CONFIG_SYNC_DIR=" + dir, "CLAUDE_CODE_PROJECTS_SESSION=1"}, "post")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		return spec(t, stdout)
	}

	t.Run("after_replacing_current_and_applied_sha_are_written", func(t *testing.T) {
		dir := setup(t)
		out := call(t, dir, text)
		context, _ := out["additionalContext"].(string)
		contains(t, context, "771dc86")
		equal(t, readFile(t, filepath.Join(dir, "current.md")), text)
		equal(t, readFile(t, filepath.Join(dir, "applied-sha")), "771dc86")
	})

	t.Run("other_text_does_not_touch_records", func(t *testing.T) {
		dir := setup(t)
		equal(t, call(t, dir, "手で書いた指示") == nil, true)
		equal(t, readFile(t, filepath.Join(dir, "applied-sha")), "7439e2d")
		_, err := os.Stat(filepath.Join(dir, "current.md"))
		equal(t, errors.Is(err, os.ErrNotExist), true)
	})
}
