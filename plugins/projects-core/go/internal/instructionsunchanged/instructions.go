// Package instructionsunchanged compares the live instructions with a git ref.
package instructionsunchanged

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "" {
		return 0
	}
	repo, ref := args[0], "origin/main"
	if len(args) > 1 && args[1] != "" {
		ref = args[1]
	}
	dir := os.Getenv("CONFIG_SYNC_DIR")
	if dir == "" {
		dir = "/mnt/project-files/config-sync"
	}
	current := dir + "/current.md"
	if info, err := os.Stat(current); err != nil || !info.Mode().IsRegular() {
		return 0
	}

	run := func(in io.Reader, out, errOut io.Writer, name string, args ...string) int {
		cmd := exec.CommandContext(ctx, name, args...)
		if _, ok := ctx.Deadline(); ok {
			cmd.WaitDelay = time.Second
		}
		if errors.Is(cmd.Err, exec.ErrDot) {
			cmd.Err = nil
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return exit.ExitCode()
			}
			return 1
		}
		return 0
	}
	capture := func(in io.Reader, errOut io.Writer, name string, args ...string) string {
		var out bytes.Buffer
		run(in, &out, errOut, name, args...)
		return out.String()
	}

	source := capture(stdin, stderr, "grep", "^原文:", current)
	projectPaths := capture(strings.NewReader(source), stderr, "grep", "-o", "projects/[^.]*")
	project := strings.TrimRight(capture(strings.NewReader(projectPaths), stderr, "cut", "-d/", "-f2"), "\n")
	if project == "" {
		project = strings.TrimRight(capture(stdin, io.Discard, "cat", dir+"/project"), "\n")
	}
	tmp := strings.TrimRight(capture(stdin, stderr, "mktemp"), "\n")
	if tmp == "" {
		return 0
	}
	defer func() {
		if ctx.Err() != nil {
			_ = os.Remove(tmp)
		}
	}()
	if expected, err := os.Create(tmp); err == nil {
		if run(stdin, expected, stderr, "git", "-C", repo, "show", ref+":common.md") != 0 {
			expected.Close()
			return 0
		}
		fmt.Fprintln(expected)
		spec := ref + ":projects/" + project + ".md"
		if project != "" && run(stdin, expected, io.Discard, "git", "-C", repo, "cat-file", "-e", spec) == 0 {
			run(stdin, expected, stderr, "git", "-C", repo, "show", spec)
			fmt.Fprintln(expected)
		}
		expected.Close()
	}
	body := capture(stdin, stderr, "sed", "$d", current)
	if run(strings.NewReader(body), stdout, stderr, "cmp", "-s", "-", tmp) == 0 {
		fmt.Fprintln(stdout, "変わりなし")
	}
	return run(stdin, stdout, stderr, "rm", "-f", tmp)
}
