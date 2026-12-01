package instructionsunchanged_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstructionsUnchanged(t *testing.T) {
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	binary := filepath.Join(t.TempDir(), "prtool")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/prtool").CombinedOutput(); err != nil {
		t.Fatalf("build prtool: %v\n%s", err, out)
	}
	plugin, err := filepath.Abs("../../..")
	must(t, err)

	setup := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		must(t, os.WriteFile(filepath.Join(root, "git"), []byte(`#!/bin/sh
printf '%s|%s|%s|%s
' "$@" >> "$CALLS"
case "$3:$4" in
  show:*:common.md) printf 'common
';;
  cat-file:-e) exit 0;;
  show:*:projects/demo.md) printf 'project
';;
  *) exit 1;;
esac
`), 0o755))
		return root
	}
	invoke := func(t *testing.T, root, want string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append([]string{"instructions-unchanged"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CLAUDE_PLUGIN_ROOT="+plugin, "CONFIG_SYNC_DIR="+root,
			"CALLS="+filepath.Join(root, "calls"), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"))
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || string(out) != want || stderr.Len() != 0 {
			t.Fatalf("exit %v, stdout %q, stderr %q; want success, stdout %q, empty stderr", err, out, stderr.String(), want)
		}
	}

	t.Run("no_repository_argument", func(t *testing.T) {
		root := setup(t)
		write(t, root, "current.md", "common\n\n原文:\n")
		invoke(t, root, "")
		assertNoCalls(t, root)
	})
	t.Run("no_current_file", func(t *testing.T) {
		root := setup(t)
		invoke(t, root, "", "repo")
		assertNoCalls(t, root)
	})
	t.Run("matching_instructions", func(t *testing.T) {
		root := setup(t)
		write(t, root, "current.md", "common\n\nproject\n\n原文: projects/demo.md")
		invoke(t, root, "変わりなし\n", "repo", "candidate")
		want := "-C|repo|show|candidate:common.md\n" +
			"-C|repo|cat-file|-e\ncandidate:projects/demo.md|||\n" +
			"-C|repo|show|candidate:projects/demo.md\n"
		if got := calls(t, root); got != want {
			t.Errorf("git calls = %q, want %q", got, want)
		}
	})
	t.Run("different_instructions", func(t *testing.T) {
		root := setup(t)
		write(t, root, "project", "demo\n")
		write(t, root, "current.md", "changed\n\nproject\n\n原文:\n")
		invoke(t, root, "", "repo")
		if got := calls(t, root); !strings.Contains(got, "origin/main:projects/demo.md") {
			t.Errorf("git calls = %q, want origin/main:projects/demo.md", got)
		}
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, root, name, contents string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(root, name), []byte(contents), 0o644))
}

func calls(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "calls"))
	must(t, err)
	return string(data)
}

func assertNoCalls(t *testing.T, root string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, "calls")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat calls: %v, want missing file", err)
	}
}
