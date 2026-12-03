package main

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

type deployRepo struct {
	artifact string
	baseDir  string
	toplevel string
	isDir    bool
}

func resolveDeployRepo(artifact string) (deployRepo, error) {
	absolute, err := filepath.Abs(artifact)
	if err != nil {
		return deployRepo{}, err
	}
	if _, err := os.Stat(absolute); err != nil {
		return deployRepo{}, failCommand("artifact-not-found", "artifact が存在しません: %s", absolute)
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return deployRepo{}, err
	}
	// The final path must not point from one repo into another via a symlink.
	if info.Mode()&os.ModeSymlink != 0 {
		return deployRepo{}, failCommand("artifact-symlink", "artifact が symlink です。実体 path を指定してください: %s", absolute)
	}
	baseDir := absolute
	if !info.IsDir() {
		baseDir = filepath.Dir(absolute)
	}
	toplevel, err := gitOutput(baseDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return deployRepo{}, failCommand("not-in-repo", "artifact が git repo に属していません: %s", absolute)
	}
	return deployRepo{absolute, baseDir, toplevel, info.IsDir()}, nil
}

func gitOutput(dir string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	output, err := command.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("Command failed: %s\n%s", strings.Join(command.Args, " "), exit.Stderr)
	}
	return trimJS(string(output)), err
}

func (repo deployRepo) gitConfig(args ...string) (string, error) {
	return gitOutput(repo.baseDir, append([]string{"config", "--local"}, args...)...)
}

func (repo deployRepo) readEndpoint() (string, error) {
	raw, err := repo.gitConfig("--get", "publicar.endpoint")
	if err != nil {
		return "", nil
	}
	origin := canonicalOrigin(raw)
	if origin == "" {
		return "", failCommand("endpoint-invalid", "保存済み endpoint が不正です: %s", raw)
	}
	return origin, nil
}

func validateBundleRoot(bundleRoot string, repo deployRepo) (string, error) {
	absolute, err := filepath.Abs(bundleRoot)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(absolute); err != nil {
		return "", failCommand("bundle-root-invalid", "--bundle-root が存在しません: %s", absolute)
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", failCommand("bundle-root-invalid", "--bundle-root が symlink です: %s", absolute)
	}
	if !info.IsDir() {
		return "", failCommand("bundle-root-invalid", "--bundle-root が directory ではありません: %s", absolute)
	}
	if _, err := os.Stat(filepath.Join(absolute, "renderer-manifest.json")); err != nil {
		return "", failCommand("bundle-root-invalid", "--bundle-root に renderer-manifest.json がありません: %s", absolute)
	}
	toplevel, err := gitOutput(absolute, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", failCommand("bundle-root-invalid", "--bundle-root が git repo に属していません: %s", absolute)
	}
	if toplevel != repo.toplevel {
		return "", failCommand("bundle-root-mismatch", "--bundle-root の repo (%s) が artifact の repo (%s) と一致しません", toplevel, repo.toplevel)
	}
	return absolute, nil
}

func canonicalOrigin(raw string) string {
	if strings.ContainsAny(raw, "?#") {
		return ""
	}
	origin, err := url.Parse(strings.TrimFunc(raw, func(r rune) bool { return r <= ' ' }))
	if err != nil || origin.Host == "" || (origin.EscapedPath() != "" && origin.EscapedPath() != "/") {
		return ""
	}
	if origin.User != nil {
		password, _ := origin.User.Password()
		if origin.User.Username() != "" || password != "" {
			return ""
		}
	}
	host := strings.ToLower(origin.Hostname())
	if strings.HasPrefix(origin.Host, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return ""
		}
		host = "[" + ip.String() + "]"
	} else if host == "" || strings.ContainsAny(host, ":[]") {
		return ""
	}
	if strings.ContainsAny(host, "%<>^|\"") || !isASCII(host) {
		return ""
	}
	switch origin.Scheme {
	case "http":
		if host != "localhost" && host != "127.0.0.1" && host != "[::1]" {
			return ""
		}
	case "https":
	default:
		return ""
	}
	if port := origin.Port(); port != "" {
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return ""
		}
		if !(origin.Scheme == "http" && value == 80 || origin.Scheme == "https" && value == 443) {
			host += ":" + strconv.FormatUint(value, 10)
		}
	}
	return origin.Scheme + "://" + host
}

func isASCII(s string) bool {
	for _, char := range s {
		if char > unicode.MaxASCII {
			return false
		}
	}
	return true
}

func trimJS(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return r == '\uFEFF' || (unicode.IsSpace(r) && r != '\u0085')
	})
}
