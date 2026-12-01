package instructionsize_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const byteLimit = 16000

func TestInstructionSize(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "prtool")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/prtool")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build prtool: %v\n%s", err, output)
	}

	t.Run("under_limit_passes", func(t *testing.T) {
		root := t.TempDir()
		common, project := "共通の指示。", "デモの指示。"
		writeFixture(t, root, "common.md", common)
		writeFixture(t, root, "projects/demo.md", project)
		stdout, code := runInstructionSize(t, binary, root)
		size := expectedSize(common, project, "demo")
		want := fmt.Sprintf("demo: %d / %d バイト（残り %d） OK\n", size, byteLimit, byteLimit-size)
		if code != 0 || stdout != want {
			t.Errorf("exit = %d, stdout = %q; want exit 0 and stdout %q", code, stdout, want)
		}
	})

	t.Run("exactly_at_limit_passes", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "common.md", "共通")
		writeFixture(t, root, "projects/demo.md", paddedProject(t, "共通", byteLimit))
		stdout, code := runInstructionSize(t, binary, root)
		want := "demo: 16000 / 16000 バイト（残り 0） OK\n"
		if code != 0 || stdout != want {
			t.Errorf("exit = %d, stdout = %q; want exit 0 and stdout %q", code, stdout, want)
		}
	})

	t.Run("one_byte_over_limit_fails", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "common.md", "共通")
		writeFixture(t, root, "projects/demo.md", paddedProject(t, "共通", byteLimit+1))
		stdout, code := runInstructionSize(t, binary, root)
		want := "demo: 16001 / 16000 バイト（残り -1） 上限超え\n"
		if code != 1 || stdout != want {
			t.Errorf("exit = %d, stdout = %q; want exit 1 and stdout %q", code, stdout, want)
		}
	})

	t.Run("size_counts_utf8_bytes_not_characters", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "common.md", "あ")
		writeFixture(t, root, "projects/demo.md", "い")
		stdout, code := runInstructionSize(t, binary, root)
		want := fmt.Sprintf("demo: %d /", expectedSize("あ", "い", "demo"))
		if code != 0 || !strings.Contains(stdout, want) {
			t.Errorf("exit = %d, stdout = %q; want exit 0 and substring %q", code, stdout, want)
		}
	})

	t.Run("projects_listed_in_sorted_order_and_one_over_fails", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "common.md", "共通")
		writeFixture(t, root, "projects/zeta.md", "z")
		writeFixture(t, root, "projects/alpha.md", strings.Repeat("a", byteLimit))
		stdout, code := runInstructionSize(t, binary, root)
		if code != 1 {
			t.Errorf("exit = %d; want 1", code)
		}
		lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if len(lines) != 2 {
			t.Fatalf("stdout = %q; want 2 lines", stdout)
		}
		if !strings.HasPrefix(lines[0], "alpha: ") || !strings.HasSuffix(lines[0], "上限超え") {
			t.Errorf("stdout line 1 = %q; want alpha first with 上限超え", lines[0])
		}
		if !strings.HasPrefix(lines[1], "zeta: ") || !strings.HasSuffix(lines[1], "OK") {
			t.Errorf("stdout line 2 = %q; want zeta second with OK", lines[1])
		}
	})

	t.Run("settings_file_shares_the_project_name", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "common.md", "共通")
		writeFixture(t, root, "projects/demo.md", "本文")
		writeFixture(t, root, "projects/demo.settings.md", "設定")
		stdout, code := runInstructionSize(t, binary, root)
		if code != 0 {
			t.Errorf("exit = %d; want 0", code)
		}
		if lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n"); len(lines) != 1 {
			t.Errorf("stdout = %q; want 1 line", stdout)
		}
		want := fmt.Sprintf("demo: %d /", expectedSize("共通", "本文", "demo"))
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q; want substring %q", stdout, want)
		}
	})

	t.Run("no_projects_prints_nothing_and_passes", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "common.md", "共通")
		stdout, code := runInstructionSize(t, binary, root)
		if code != 0 || stdout != "" {
			t.Errorf("exit = %d, stdout = %q; want exit 0 and empty stdout", code, stdout)
		}
	})

	t.Run("missing_common_file_fails", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "projects/demo.md", "本文")
		stdout, code := runInstructionSize(t, binary, root)
		if code == 0 || stdout != "" {
			t.Errorf("exit = %d, stdout = %q; want nonzero exit and empty stdout", code, stdout)
		}
	})
}

func expectedSize(common, project, name string) int {
	text := fmt.Sprintf("%s\n%s\n原文: u-ichi/claude-projects-config@0000000（common.md + projects/%s.md）", common, project, name)
	return len(text)
}

func paddedProject(t *testing.T, common string, size int) string {
	t.Helper()
	project := strings.Repeat("あ", 10)
	padding := size - expectedSize(common, project, "demo")
	if padding < 0 {
		t.Fatalf("fixture exceeds target size %d by %d bytes before padding", size, -padding)
	}
	return project + strings.Repeat("a", padding)
}

func writeFixture(t *testing.T, root, path, content string) {
	t.Helper()
	fullPath := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runInstructionSize(t *testing.T, binary, root string) (stdout string, code int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, "instruction-size")
	cmd.Dir = root
	output, err := cmd.Output()
	if err == nil {
		return string(output), 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("run instruction-size: %v", err)
	}
	if len(exit.Stderr) > 0 {
		t.Logf("stderr: %s", exit.Stderr)
	}
	return string(output), exit.ExitCode()
}
