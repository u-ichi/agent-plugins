package reflect

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type repository string

func findRepo(root string) (repository, error) {
	const name = "claude-projects-config"
	var found []string
	roots := []string{root}
	if strings.ContainsAny(root, "*?[") {
		roots, _ = filepath.Glob(root)
	}
	for _, dir := range roots {
		if direct := join(dir, name); existsPath(direct) {
			found = append(found, direct)
		}
		scan := dir
		if scan == "" {
			scan = "."
		}
		children, _ := os.ReadDir(scan)
		for _, child := range children {
			if strings.HasPrefix(child.Name(), ".") {
				continue
			}
			nested := join(join(dir, child.Name()), name)
			if existsPath(nested) {
				found = append(found, nested)
			}
		}
	}
	if len(found) > 0 {
		sort.Strings(found)
		return repository(found[0]), nil
	}
	const path = "/tmp/cpc/claude-projects-config"
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		args := []string{"clone", "-q", "--depth=200", "https://github.com/u-ichi/claude-projects-config.git", path}
		_, _, status, err := runGit(90*time.Second, args)
		if err != nil {
			return "", err
		}
		if status != 0 {
			return "", fmt.Errorf("Command %s returned non-zero exit status %d.", pythonList(append([]string{"git"}, args...)), status)
		}
	}
	return path, nil
}

func existsPath(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (r repository) command(args ...string) (stdout, stderr string, status int, err error) {
	out, detail, status, err := runGit(60*time.Second, append([]string{"-C", string(r)}, args...))
	if err != nil {
		return "", "", status, err
	}
	stdout, err = decodeText(out)
	if err != nil {
		return "", "", status, err
	}
	stderr, err = decodeText(detail)
	return stdout, stderr, status, err
}

func (r repository) git(args ...string) (string, error) {
	stdout, stderr, status, err := r.command(args...)
	if err != nil {
		return "", err
	}
	if status != 0 {
		if detail := trimSpace(stderr); detail != "" {
			return "", errors.New(detail)
		}
		return "", fmt.Errorf("git %s が失敗した", strings.Join(args, " "))
	}
	return stdout, nil
}

func (r repository) exists(ref string) (bool, error) {
	_, _, status, err := r.command("cat-file", "-e", ref)
	return status == 0, err
}

func (r repository) sameIfExists(ref string, paths []string) (bool, error) {
	exists, err := r.exists(ref)
	if err != nil || !exists {
		return false, err
	}
	_, _, status, err := r.command(append([]string{"diff", "--quiet", ref, originMain, "--"}, paths...)...)
	return status == 0, err
}

func (r repository) body(paths []string) (string, string, error) {
	common, err := r.git("show", originMain+":"+paths[0])
	if err != nil {
		return "", "", err
	}
	body := common + "\n"
	if len(paths) == 2 {
		ref := originMain + ":" + paths[1]
		exists, err := r.exists(ref)
		if err != nil {
			return "", "", err
		}
		if exists {
			project, err := r.git("show", ref)
			if err != nil {
				return "", "", err
			}
			return body + project + "\n", strings.Join(paths, " + "), nil
		}
	}
	return body, paths[0], nil
}

func (r repository) log(applied string, paths []string) (string, error) {
	revisions := "-1"
	if applied != "" {
		exists, err := r.exists(applied)
		if err != nil {
			return "", err
		}
		if exists {
			revisions = applied + ".." + originMain
		}
	}
	text, err := r.git(append([]string{"log", "--format=%h %s", revisions, "--"}, paths...)...)
	lines := strings.Split(text, "\n")
	return strings.Trim(strings.Join(lines[:min(5, len(lines))], "、"), "、"), err
}

func runGit(timeout time.Duration, args []string) ([]byte, []byte, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, nil, 0, fmt.Errorf("Command %s timed out after %.0f seconds", pythonList(cmd.Args), timeout.Seconds())
	}
	status := 0
	if runErr != nil {
		var exit *exec.ExitError
		if !errors.As(runErr, &exit) {
			if errors.Is(runErr, exec.ErrNotFound) {
				runErr = &os.PathError{Path: "git", Err: syscall.ENOENT}
			}
			return nil, nil, 0, runErr
		}
		status = exit.ExitCode()
		if wait, ok := exit.Sys().(syscall.WaitStatus); ok && wait.Signaled() {
			status = -int(wait.Signal())
		}
	}
	return stdout.Bytes(), stderr.Bytes(), status, nil
}

func decodeText(data []byte) (string, error) {
	for i := 0; i < len(data); {
		r, n := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && n == 1 {
			reason := "invalid start byte"
			end := i + 1
			if data[i] >= 0xc2 && data[i] <= 0xf4 {
				reason = "invalid continuation byte"
				for end < len(data) && !utf8.FullRune(data[i:end+1]) {
					end++
				}
				if end == len(data) {
					reason = "unexpected end of data"
				}
			}
			if end == i+1 {
				return "", fmt.Errorf("'utf-8' codec can't decode byte 0x%02x in position %d: %s", data[i], i, reason)
			}
			return "", fmt.Errorf("'utf-8' codec can't decode bytes in position %d-%d: %s", i, end-1, reason)
		}
		i += n
	}
	return newlines.Replace(string(data)), nil
}

func pythonList(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = pythonQuote(arg)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func pythonQuote(value string) string {
	quote := "'"
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = "\""
	}
	var out strings.Builder
	out.WriteString(quote)
	for _, r := range value {
		switch {
		case string(r) == quote || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString("\\n")
		case r == '\r':
			out.WriteString("\\r")
		case r == '\t':
			out.WriteString("\\t")
		case r == ' ' || strconv.IsPrint(r):
			out.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&out, "\\x%02x", r)
		case r <= 0xffff:
			fmt.Fprintf(&out, "\\u%04x", r)
		default:
			fmt.Fprintf(&out, "\\U%08x", r)
		}
	}
	out.WriteString(quote)
	return out.String()
}

func failureText(err error) string {
	var path *os.PathError
	var errno syscall.Errno
	if errors.As(err, &path) && errors.As(path.Err, &errno) {
		message := errno.Error()
		if message != "" {
			message = strings.ToUpper(message[:1]) + message[1:]
		}
		return fmt.Sprintf("[Errno %d] %s: %s", errno, message, pythonQuote(path.Path))
	}
	return err.Error()
}

func pythonISOError(stamp string, err error) error {
	switch {
	case stamp[:4] == "0000":
		return errors.New("year 0 is out of range")
	case err != nil && strings.Contains(err.Error(), "month out of range"):
		return errors.New("month must be in 1..12")
	case err != nil && strings.Contains(err.Error(), "day out of range"):
		return errors.New("day is out of range for month")
	case err != nil && strings.Contains(err.Error(), "hour out of range"):
		return errors.New("hour must be in 0..23")
	case err != nil && strings.Contains(err.Error(), "minute out of range"):
		return errors.New("minute must be in 0..59")
	default:
		return fmt.Errorf("Invalid isoformat string: %s", pythonQuote(strings.Replace(stamp, " ", "T", 1)))
	}
}
