package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

type fixture struct {
	t                                         *testing.T
	root, bare, seed, clone, state, orca, bin string
}

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected absent %s: %v", path, err)
	}
}

func equal(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("got %q; want %q", got, want)
	}
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	v, e := git(dir, args...)
	if e != nil {
		t.Fatal(e)
	}
	return strings.TrimSpace(v)
}

const repoName = "example-org/project-settings"
const leaf = "projects/g/p"

var sharedTestBin string

func TestMain(m *testing.M) {
	tmp, err := os.MkdirTemp("", "projects-core2-testbin-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	sharedTestBin = filepath.Join(tmp, "cli")
	cmd := exec.Command("go", "build", "-o", sharedTestBin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "go build: %v\n%s\n", err, out)
		os.RemoveAll(tmp)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(tmp)
	os.Exit(code)
}

func setup(t *testing.T) fixture {
	t.Helper()
	r := t.TempDir()
	f := fixture{
		t:     t,
		root:  r,
		bare:  r + "/origin.git",
		seed:  r + "/seed",
		state: r + "/state",
		orca:  r + "/orca-projects",
		clone: r + "/homes/b/project-settings",
		bin:   sharedTestBin,
	}
	t.Setenv("HOME", r+"/home")
	t.Setenv("TMPDIR", r)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("PROJECTS_CORE2_DIR", f.state)
	t.Setenv("PROJECTS_CORE_DIR", "")
	t.Setenv("PROJECTS_CORE2_REPO_ROOT", r+"/homes")
	t.Setenv("PROJECTS_CORE_REPO_ROOT", "")
	t.Setenv("ORCA_PROJECTS_DIR", f.orca)
	t.Setenv("ORCA_PROJECT", "")
	t.Setenv("ORCA_PROJECTS_BIN", "")
	t.Setenv("PROJECTS_CORE2_ORCA_MAX_BYTES", "")
	real, e := exec.LookPath("git")
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("REAL_GIT", real)
	t.Setenv("BARE", f.bare)
	wrapper := r + "/bin/git"
	put(t, wrapper, `#!/bin/sh
case "$1" in
 fetch|clone) exec "$REAL_GIT" -c "url.file://$BARE.insteadOf=https://github.com/example-org/project-settings.git" -c "url.file://$BARE.insteadOf=git@github.com:EXAMPLE-ORG/Project-Settings" -c "url.file://$BARE.insteadOf=ssh://git@GitHub.com/Example-Org/PROJECT-SETTINGS.git" -c "url.file://$BARE.insteadOf=https://github.com/EXAMPLE-ORG/PROJECT-SETTINGS" "$@" ;;
 *) exec "$REAL_GIT" "$@" ;;
esac
`)
	if err := os.Chmod(wrapper, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(wrapper)+":"+os.Getenv("PATH"))
	mustGit(t, "", "init", "-q", "--bare", "-b", "main", f.bare)
	put(t, f.seed+"/AGENTS.md", "全体\n")
	put(t, f.seed+"/projects/g/AGENTS.md", "group")
	put(t, f.seed+"/"+leaf+"/AGENTS.md", "個別\n")
	put(t, f.seed+"/projects/p/AGENTS.md", "direct")
	f.commit("instructions")
	mustGit(t, "", "clone", "-q", f.bare, f.clone)
	mustGit(t, f.clone, "remote", "set-url", "origin", "git@github.com:EXAMPLE-ORG/Project-Settings")
	return f
}

func (f fixture) commit(msg string) string {
	f.t.Helper()
	base := []string{"--git-dir=" + f.bare, "--work-tree=" + f.seed}
	mustGit(f.t, f.seed, append(base, "add", "-A")...)
	mustGit(f.t, f.seed, append(base, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm", msg)...)
	return mustGit(f.t, f.bare, "rev-parse", "--short=7", "main")
}

func (f fixture) cli(code int, input string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command(f.bin, args...)
	cmd.Dir = f.clone
	cmd.Stdin = strings.NewReader(input)
	var detail strings.Builder
	cmd.Stderr = &detail
	out, err := cmd.Output()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
		f.t.Fatalf("%v: %v, %s, %s", args, err, out, detail.String())
	}
	return string(out)
}

func (f fixture) init(project string) {
	f.t.Helper()
	f.cli(0, "", "init", "--repo", repoName, "--project", project)
}

func (f fixture) expect(project, body, src string) string {
	f.t.Helper()
	f.init(project)
	sha := mustGit(f.t, f.bare, "rev-parse", "--short=7", "main")
	want := body + "原文: " + repoName + "@" + sha + "（" + src + "）"
	out := f.cli(0, "", "reflect")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "main が "+sha+" に進み") || !strings.Contains(lines[1], f.state+"/next.md") {
		f.t.Fatal(out)
	}
	equal(f.t, read(f.t, f.state+"/next.md"), want)
	return want
}

func TestReflect(t *testing.T) {
	f := setup(t)
	put(t, f.clone+"/AGENTS.md", "uncommitted")
	next := f.expect(leaf, "全体\n\ngroup\n個別\n\n", "AGENTS.md + projects/g/AGENTS.md + projects/g/p/AGENTS.md")
	sha := mustGit(t, f.bare, "rev-parse", "--short=7", "main")
	old := strings.Replace(next, "AGENTS.md + projects/g/AGENTS.md + projects/g/p/AGENTS.md", "common.md + projects/p.md", 1)
	put(t, f.state+"/current.md", old)
	equal(t, f.cli(0, "", "instructions-unchanged"), "変わった\n")
	os.Remove(f.state + "/requested")
	if !strings.Contains(f.cli(0, "", "reflect"), "update_project_settings") {
		t.Fatal("old source list suppressed replacement")
	}
	put(t, f.state+"/current.md", strings.Replace(next, "@"+sha, "@1234567890", 1))
	equal(t, f.cli(0, "", "reflect"), "反映 変わりなし "+sha+"\n")
	equal(t, read(t, f.state+"/applied-sha"), sha)
	equal(t, f.cli(0, "", "instructions-unchanged"), "変わりなし\n")
	f.expectMissingRefFailure()
	if err := os.Remove(f.seed + "/projects/g/AGENTS.md"); err != nil {
		t.Fatal(err)
	}
	f.commit("remove group")
	f.expect(leaf, "全体\n\n個別\n\n", "AGENTS.md + projects/g/p/AGENTS.md")
	f.expect("projects/p", "全体\n\ndirect\n", "AGENTS.md + projects/p/AGENTS.md")
}

func (f fixture) expectMissingRefFailure() {
	f.t.Helper()
	out := f.cli(0, "", "instructions-unchanged", "missing")
	prefix := "失敗: projects-core2 instructions-unchanged が止まった（missing: "
	if !strings.HasPrefix(out, prefix) || !strings.HasSuffix(out, "）\n") || strings.Count(out, "\n") != 1 {
		f.t.Fatalf("unexpected failure message: %q", out)
	}
}

func TestUnconfiguredAndInit(t *testing.T) {
	f := setup(t)
	for _, partial := range []string{"", "repo", "project-dir"} {
		if partial != "" {
			put(t, f.state+"/"+partial, "unused")
		}
		equal(t, f.cli(0, "", "reflect"), "反映 未設定\n")
		equal(t, f.cli(0, "", "instructions-unchanged"), "未設定\n")
		if partial == "" {
			absent(t, f.state)
		} else {
			files, err := os.ReadDir(f.state)
			if err != nil || len(files) != 1 {
				t.Fatal(files, err)
			}
			os.Remove(f.state + "/" + partial)
		}
	}
	f.cli(1, "", "init", "--repo", repoName, "--project", "projects/missing")
	f.cli(2, "", "init", "--repo", repoName, "--project", "../x")
	absent(t, f.state+"/repo")
	absent(t, f.state+"/project-dir")
	f.init(leaf)
	equal(t, f.cli(0, "", "instructions-unchanged"), "変わった\n")
	f.expectMissingRefFailure()
	put(t, f.state+"/current.md", "keep")
	equal(t, f.cli(0, "", "init", "--remove"), "切り替え前: "+f.state+"/before-init.md\n")
	absent(t, f.state+"/repo")
	absent(t, f.state+"/project-dir")
	absent(t, f.state+"/target")
	equal(t, read(t, f.state+"/current.md"), "keep")

	f.init(leaf)
	previous := f.state + "/previous.md"
	put(t, previous, "前の指示\n")
	relative, err := filepath.Rel(f.clone, f.state)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROJECTS_CORE2_DIR", "")
	t.Setenv("PROJECTS_CORE_DIR", relative)
	equal(t, f.cli(0, "", "init", "--remove"), "直前の指示: "+previous+"\n切り替え前: "+f.state+"/before-init.md\n")
	absent(t, f.state+"/repo")
	absent(t, f.state+"/project-dir")
	equal(t, read(t, previous), "前の指示\n")

	t.Setenv("PROJECTS_CORE2_DIR", f.state)
	f.init(leaf)
	beforeInit := f.state + "/before-init.md"
	put(t, beforeInit, "切り替え前の指示\n")
	equal(t, f.cli(0, "", "init", "--remove"), "直前の指示: "+previous+"\n切り替え前: "+beforeInit+"\n")
	equal(t, read(t, beforeInit), "切り替え前の指示\n")
}

func TestInitCurrent(t *testing.T) {
	f := setup(t)
	put(t, f.root+"/empty.md", "")
	put(t, f.root+"/invalid.md", "\xff")
	for _, name := range []string{"empty.md", "missing.md", "invalid.md"} {
		f.cli(1, "", "init", "--repo", repoName, "--project", leaf, "--current", f.root+"/"+name)
		absent(t, f.state+"/repo")
		absent(t, f.state+"/project-dir")
		absent(t, f.state+"/current.md")
		absent(t, f.state+"/before-init.md")
	}

	const instructions = " 今の指示\r\n\n"
	path := f.root + "/instructions.md"
	put(t, path, instructions)
	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--current", path)
	equal(t, read(t, f.state+"/current.md"), instructions)
	equal(t, read(t, f.state+"/before-init.md"), instructions)
	f.cli(2, "", "init", "--remove", "--current", path)
	equal(t, read(t, f.state+"/repo"), repoName+"\n")
	equal(t, read(t, f.state+"/project-dir"), leaf+"\n")

	second := f.root + "/second.md"
	put(t, second, "二回目の指示\n")
	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--current", second)
	equal(t, read(t, f.state+"/current.md"), "二回目の指示\n")
	equal(t, read(t, f.state+"/before-init.md"), instructions)
	f.cli(1, "", "init", "--repo", repoName, "--project", leaf, "--current", f.root+"/empty.md")
	equal(t, read(t, f.state+"/before-init.md"), instructions)
	equal(t, f.cli(0, "", "init", "--remove"), "切り替え前: "+f.state+"/before-init.md\n")
	equal(t, read(t, f.state+"/before-init.md"), instructions)
}

func TestReinitRequestsAgain(t *testing.T) {
	f := setup(t)
	sha := mustGit(t, f.bare, "rev-parse", "--short=7", "main")
	f.init(leaf)
	f.cli(0, "", "reflect")
	equal(t, f.cli(0, "", "reflect"), "反映 "+sha+" 依頼済み\n")
	f.cli(0, "", "init", "--remove")
	path := f.root + "/instructions.md"
	put(t, path, "別の指示\n")
	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--current", path)
	absent(t, f.state+"/requested")
	absent(t, f.state+"/applied-sha")
	if !strings.Contains(f.cli(0, "", "reflect"), "update_project_settings") {
		t.Fatal("not requested again after init --current")
	}
	put(t, f.state+"/applied-sha", sha)
	f.init(leaf)
	absent(t, f.state+"/current.md")
	absent(t, f.state+"/applied-sha")
	if !strings.Contains(f.cli(0, "", "reflect"), "update_project_settings") {
		t.Fatal("not requested again after re-init")
	}
}

func TestInitFetchesMain(t *testing.T) {
	f := setup(t)
	put(t, f.seed+"/projects/new/AGENTS.md", "新規\n")
	f.commit("add project")
	f.cli(0, "", "init", "--repo", repoName, "--project", "projects/new")
	equal(t, read(t, f.state+"/project-dir"), "projects/new\n")
}

func TestBeforeInit(t *testing.T) {
	f := setup(t)
	before := f.state + "/before-init.md"
	write := func(name, body string) string {
		put(t, f.root+"/"+name, body)
		return f.root + "/" + name
	}
	init := func(args ...string) {
		f.cli(0, "", append([]string{"init", "--repo", repoName, "--project", leaf}, args...)...)
	}
	init("--current", write("a.md", "A\n"))
	equal(t, read(t, before), "A\n")
	init("--current", write("managed.md", "管理された指示\n"))
	equal(t, read(t, before), "A\n")
	f.cli(0, "", "init", "--remove")
	equal(t, read(t, before), "A\n")
	init("--current", write("b.md", "B\n"))
	equal(t, read(t, before), "B\n")
	f.cli(0, "", "init", "--remove")
	init()
	equal(t, read(t, before), "")
	absent(t, f.state+"/current.md")
	equal(t, f.cli(0, "", "init", "--remove"), "切り替え前: "+before+"\n")
	equal(t, read(t, before), "")
	os.Remove(before)
	init("--current", write("managed.md", "管理された指示\n"))
	equal(t, read(t, before), "管理された指示\n")
}

func TestRequests(t *testing.T) {
	f := setup(t)
	f.init(leaf)
	sha := mustGit(t, f.bare, "rev-parse", "--short=7", "main")
	f.cli(0, "", "reflect")
	waiting := "反映 " + sha + " 依頼済み\n"
	equal(t, f.cli(0, "", "reflect"), waiting)
	age := func(hours int) {
		p := f.state + "/requested"
		var r map[string]any
		if e := json.Unmarshal([]byte(read(t, p)), &r); e != nil {
			t.Fatal(e)
		}
		r["At"] = time.Now().UTC().Add(-time.Duration(hours) * time.Hour)
		b, _ := json.Marshal(r)
		put(t, p, string(b))
	}
	age(3)
	if !strings.Contains(f.cli(0, "", "reflect"), "update_project_settings") {
		t.Fatal("no retry")
	}
	equal(t, f.cli(0, "", "reflect"), waiting)
	age(3)
	equal(t, f.cli(0, "", "reflect"), "失敗: "+sha+" の置き換えを確認できない（applied-sha は なし）\n")
	if err := os.Remove(f.state + "/requested"); err != nil {
		t.Fatal(err)
	}
	f.cli(0, "", "reflect")
	age(6)
	equal(t, f.cli(0, "", "reflect"), "失敗: "+sha+" の置き換えを確認できない（applied-sha は なし）\n")

	rest := strings.TrimPrefix(read(t, f.state+"/next.md"), "全体\n")
	body := strings.Repeat("文", 16000-len(utf16.Encode([]rune(rest)))-2) + "𠮷"
	put(t, f.seed+"/AGENTS.md", body)
	sha = f.commit("at limit")
	out := f.cli(0, "", "reflect")
	if !strings.HasPrefix(out, "反映 "+sha+"（依頼した）\n") || !strings.Contains(out, "update_project_settings") {
		t.Fatal(out)
	}

	put(t, f.seed+"/AGENTS.md", body+"文")
	sha = f.commit("oversize")
	out = f.cli(0, "", "reflect")
	equal(t, out, fmt.Sprintf("反映 %s 上限超え\nmain %s の指示が 16,000 文字の上限を超えた（16001 文字）ので反映していません。設定リポジトリで指示を削るか書き直して上限に収める PR を出してください。\n", sha, sha))
	equal(t, f.cli(0, "", "reflect"), "反映 "+sha+" 上限超え\n")
}

func TestHooks(t *testing.T) {
	f := setup(t)
	f.init(leaf)
	f.cli(0, "", "reflect")
	next := read(t, f.state+"/next.md")
	event := func(tool, body string) string {
		b, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]string{"instructions": body}})
		return string(b)
	}
	const tool = "mcp__hearthbot__update_project_settings"
	for _, input := range []string{event("other", next), event(tool, "other")} {
		equal(t, f.cli(0, input, "hook", "config-sync"), "")
		absent(t, f.state+"/current.md")
		absent(t, f.state+"/applied-sha")
	}
	out := f.cli(0, event(tool, " "+next+"\n"), "hook", "config-sync")
	if !strings.Contains(out, "additionalContext") {
		t.Fatal(out)
	}
	equal(t, read(t, f.state+"/current.md"), next)
	equal(t, read(t, f.state+"/applied-sha"), mustGit(t, f.bare, "rev-parse", "--short=7", "main"))
	absent(t, f.state+"/previous.md")
	put(t, f.state+"/before-init.md", "切り替え前\n")

	replacement := next + "\n"
	put(t, f.state+"/next.md", replacement)
	for range 2 {
		f.cli(0, event(tool, " "+replacement+"\n"), "hook", "config-sync")
		equal(t, read(t, f.state+"/current.md"), replacement)
		equal(t, read(t, f.state+"/previous.md"), next)
		equal(t, read(t, f.state+"/before-init.md"), "切り替え前\n")
	}

	f.cli(0, "", "init", "--remove")
	os.Remove(f.state + "/current.md")
	os.Remove(f.state + "/applied-sha")
	equal(t, f.cli(0, event(tool, replacement), "hook", "config-sync"), "")
	absent(t, f.state+"/current.md")
	absent(t, f.state+"/applied-sha")
}

func TestWorktree(t *testing.T) {
	f := setup(t)
	absent(t, f.state)
	size := f.cli(0, "", "instruction-size")
	if strings.Count(size, "\n") != 2 || strings.Contains(size, "projects/g:") {
		t.Fatal(size)
	}
	path := f.clone + "/projects/p/AGENTS.md"
	rest := "全体\n\n\n原文: " + repoName + "@0000000（AGENTS.md + projects/p/AGENTS.md）"
	body := strings.Repeat("文", 16000-len(utf16.Encode([]rune(rest)))-2) + "𠮷"
	put(t, path, body)
	if size := f.cli(0, "", "instruction-size"); !strings.Contains(size, "projects/p: 16000 / 16000 文字（残り 0） OK\n") {
		t.Fatal(size)
	}
	put(t, path, body+"文")
	if size := f.cli(1, "", "instruction-size"); !strings.Contains(size, "projects/p: 16001 / 16000 文字（残り -1） 上限超え\n") {
		t.Fatal(size)
	}
	absent(t, f.state)
}

func TestOrigin(t *testing.T) {
	f := setup(t)
	wrong := f.root + "/homes/a/project-settings"
	mustGit(t, "", "clone", "-q", f.bare, wrong)
	mustGit(t, wrong, "remote", "set-url", "origin", "https://github.com/other/project-settings.git")
	mustGit(t, wrong, "update-ref", "-d", "refs/remotes/origin/main")
	f.init(leaf)

	last := f.root + "/homes/c/project-settings"
	mustGit(t, "", "clone", "-q", f.bare, last)
	mustGit(t, last, "remote", "set-url", "origin", "ssh://git@GitHub.com/Example-Org/PROJECT-SETTINGS.git")
	mustGit(t, last, "update-ref", "-d", "refs/remotes/origin/main")
	f.init(leaf)

	cache := f.root + "/projects-core2/project-settings"
	mustGit(t, "", "clone", "-q", f.bare, cache)
	mustGit(t, cache, "remote", "set-url", "origin", "https://github.com/other/project-settings")
	t.Setenv("PROJECTS_CORE2_REPO_ROOT", f.root+"/homes/a")
	f.init(leaf)
	equal(t, mustGit(t, cache, "remote", "get-url", "origin"), "https://github.com/"+repoName+".git")
	put(t, cache+"/keep", "ok")
	mustGit(t, cache, "remote", "set-url", "origin", "https://github.com/EXAMPLE-ORG/PROJECT-SETTINGS")
	f.init(leaf)
	equal(t, read(t, cache+"/keep"), "ok")
}

func TestEmptyInstructions(t *testing.T) {
	f := setup(t)
	const path = "projects/p/AGENTS.md"
	for _, tc := range []struct{ content, body, sources string }{
		{"", "全体\n\n", "AGENTS.md"},
		{" \n", "全体\n\n \n\n", "AGENTS.md + " + path},
	} {
		put(t, f.seed+"/"+path, tc.content)
		f.commit("update project instructions")
		mustGit(t, f.clone, "fetch", "origin", "main")
		want := f.expect("projects/p", tc.body, tc.sources)
		put(t, f.state+"/current.md", want)
		equal(t, f.cli(0, "", "instructions-unchanged"), "変わりなし\n")

		put(t, f.clone+"/"+path, tc.content)
		size := f.cli(0, "", "instruction-size", "--repo", repoName)
		n := len(utf16.Encode([]rune(want)))
		line := fmt.Sprintf("projects/p: %d / 16000 文字（残り %d） OK\n", n, 16000-n)
		if !strings.Contains(size, line) {
			t.Fatalf("got %q; want line %q", size, line)
		}
	}
}

func TestTargetSpecificAssemblyAndSize(t *testing.T) {
	f := setup(t)
	put(t, f.seed+"/AGENTS.claude.md", "ルートClaude専用")
	put(t, f.seed+"/AGENTS.orca.md", "ルートOrca専用")
	put(t, f.seed+"/"+leaf+"/AGENTS.claude.md", "個別Claude専用")
	put(t, f.seed+"/"+leaf+"/AGENTS.orca.md", "個別Orca専用")
	put(t, f.seed+"/projects/orca-only/AGENTS.orca.md", "Orcaのみ")
	sha := f.commit("add target specific instructions")
	mustGit(t, f.clone, "fetch", "origin", "main")
	mustGit(t, f.clone, "reset", "--hard", "origin/main")

	// Claude target omits AGENTS.orca.md and rejects projects that only have AGENTS.orca.md.
	f.cli(1, "", "init", "--repo", repoName, "--project", "projects/orca-only", "--target", "claude")
	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--target", "claude")
	f.cli(0, "", "reflect")
	wantClaude := "全体\n\nルートClaude専用\ngroup\n個別\n\n個別Claude専用\n" +
		"原文: " + repoName + "@" + sha + "（AGENTS.md + AGENTS.claude.md + projects/g/AGENTS.md + projects/g/p/AGENTS.md + projects/g/p/AGENTS.claude.md）"
	equal(t, read(t, f.state+"/next.md"), wantClaude)

	// Orca target uses per-project state dir when PROJECTS_CORE2_DIR is unset.
	t.Setenv("PROJECTS_CORE2_DIR", "")
	f.cli(0, "", "init", "--repo", repoName, "--project", "projects/orca-only", "--orca-project", "only")
	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--orca-project", "alpha")
	f.cli(0, "", "reflect", "--orca-project", "alpha", "--request-only")
	orcaState := filepath.Join(f.orca, "projects", "alpha", "config-sync")
	wantOrca := "全体\n\nルートOrca専用\ngroup\n個別\n\n個別Orca専用\n" +
		"原文: " + repoName + "@" + sha + "（AGENTS.md + AGENTS.orca.md + projects/g/AGENTS.md + projects/g/p/AGENTS.md + projects/g/p/AGENTS.orca.md）"
	equal(t, read(t, orcaState+"/next.md"), wantOrca)

	// instruction-size automatically enters "all" mode when AGENTS.<target>.md files exist.
	allSize := f.cli(0, "", "instruction-size")
	if !strings.Contains(allSize, "projects/g/p [claude]:") || !strings.Contains(allSize, "projects/g/p [orca]:") {
		t.Fatalf("expected both claude and orca lines, got %q", allSize)
	}
	overBytes := f.cli(1, "", "instruction-size", "--target", "orca", "--orca-max-bytes", "32")
	if !strings.Contains(overBytes, "上限超え") {
		t.Fatalf("expected byte limit failure, got %q", overBytes)
	}
}

func TestOrcaDirectApplyAndSkillOnlySync(t *testing.T) {
	f := setup(t)
	t.Setenv("PROJECTS_CORE2_DIR", "")

	callsLog := filepath.Join(f.root, "orca-projects-calls.log")
	mockBin := filepath.Join(f.root, "bin", "orca-projects")
	put(t, mockBin, fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
`, callsLog))
	if err := os.Chmod(mockBin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORCA_PROJECTS_BIN", mockBin)

	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--orca-project", "dashboard")
	orcaState := filepath.Join(f.orca, "projects", "dashboard", "config-sync")
	sha1 := mustGit(t, f.bare, "rev-parse", "--short=7", "main")

	// First reflect directly invokes orca-projects project update-settings and commits state.
	out1 := f.cli(0, "", "reflect", "--orca-project", "dashboard")
	equal(t, out1, "反映 "+sha1+"（適用した）\n")
	equal(t, read(t, orcaState+"/applied-sha"), sha1)
	equal(t, read(t, orcaState+"/current.md"), read(t, orcaState+"/next.md"))
	log1 := read(t, callsLog)
	if !strings.Contains(log1, "project update-settings --project dashboard --instructions-file "+orcaState+"/next.md") ||
		!strings.Contains(log1, "--sha "+sha1) {
		t.Fatalf("unexpected orca-projects invocation: %q", log1)
	}

	// Repeating reflect on the same commit must not call orca-projects again.
	equal(t, f.cli(0, "", "reflect", "--orca-project", "dashboard"), "反映 変わりなし "+sha1+"\n")
	equal(t, read(t, callsLog), log1)

	// New commit that updates only a skill file (no AGENTS.md change) still calls update-settings once for the new SHA.
	put(t, f.seed+"/plugins/sample/skills/rule/SKILL.md", "---\nname: rule\n---\n# rule\n")
	sha2 := f.commit("update skill only")
	equal(t, f.cli(0, "", "reflect", "--orca-project", "dashboard"), "反映 変わりなし "+sha2+"\n")
	equal(t, read(t, orcaState+"/applied-sha"), sha2)
	log2 := read(t, callsLog)
	if strings.Count(strings.TrimSpace(log2), "\n") != 1 || !strings.Contains(log2, "--sha "+sha2) {
		t.Fatalf("expected second update-settings call for skill-only commit, got %q", log2)
	}

	// Subsequent reflect on sha2 does not call update-settings again.
	equal(t, f.cli(0, "", "reflect", "--orca-project", "dashboard"), "反映 変わりなし "+sha2+"\n")
	equal(t, read(t, callsLog), log2)
}

func TestOrcaRequestOnlyAndRecordApplied(t *testing.T) {
	f := setup(t)
	t.Setenv("PROJECTS_CORE2_DIR", "")
	t.Setenv("ORCA_PROJECTS_BIN", filepath.Join(f.root, "missing-orca-projects"))

	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--orca-project", "ops")
	orcaState := filepath.Join(f.orca, "projects", "ops", "config-sync")
	sha1 := mustGit(t, f.bare, "rev-parse", "--short=7", "main")

	out := f.cli(0, "", "reflect", "--orca-project", "ops")
	if !strings.HasPrefix(out, "反映 "+sha1+"（依頼した）\n") ||
		!strings.Contains(out, "orca-projects project update-settings --project ops") ||
		!strings.Contains(out, "projects-core2 record-applied --orca-project ops") {
		t.Fatalf("unexpected orca request text: %q", out)
	}
	equal(t, f.cli(0, "", "reflect", "--orca-project", "ops"), "反映 "+sha1+" 依頼済み\n")

	f.cli(0, "", "record-applied", "--orca-project", "ops")
	equal(t, read(t, orcaState+"/applied-sha"), sha1)
	absent(t, orcaState+"/requested")
	equal(t, f.cli(0, "", "reflect", "--orca-project", "ops"), "反映 変わりなし "+sha1+"\n")

	// Byte limit check on Orca reflect.
	t.Setenv("PROJECTS_CORE2_ORCA_MAX_BYTES", "40")
	put(t, f.seed+"/"+leaf+"/AGENTS.md", "バイト上限を超えるための長めの個別プロジェクト指示テキストです。\n")
	sha2 := f.commit("exceed orca byte limit")
	limitOut := f.cli(0, "", "reflect", "--orca-project", "ops")
	if !strings.HasPrefix(limitOut, "反映 "+sha2+" 上限超え\n") || !strings.Contains(limitOut, "40 バイトの上限を超えた") {
		t.Fatalf("expected orca byte limit message, got %q", limitOut)
	}
	equal(t, f.cli(0, "", "reflect", "--orca-project", "ops"), "反映 "+sha2+" 上限超え\n")
}

func TestBindAndResolveWorktree(t *testing.T) {
	f := setup(t)
	realRepo := filepath.Join(f.root, "real-repo", ".claude", "worktrees", "wt-1")
	nested := filepath.Join(realRepo, "internal", "service")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	aliasParent := filepath.Join(f.root, "alias-parent")
	if err := os.Symlink(filepath.Dir(realRepo), aliasParent); err != nil {
		t.Fatal(err)
	}
	symlinkWT := filepath.Join(aliasParent, "wt-1")

	instPath := filepath.Join(f.orca, "projects", "ops", "config-sync", "current.md")
	skillsDir := filepath.Join(f.orca, "projects", "ops", "skills")
	put(t, instPath, "指示本文\n")
	if err := os.MkdirAll(skillsDir, 0700); err != nil {
		t.Fatal(err)
	}

	bindingFile := strings.TrimSpace(f.cli(0, "", "bind-worktree",
		"--cwd", symlinkWT,
		"--instructions", instPath,
		"--skills-root", skillsDir,
		"--project", "ops",
	))
	if !strings.HasPrefix(bindingFile, filepath.Join(f.orca, "worktree-bindings")) {
		t.Fatalf("unexpected binding file path: %q", bindingFile)
	}

	// Ensure no files were created inside the worktree itself.
	entries, err := os.ReadDir(realRepo)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "internal" {
		t.Fatalf("worktree was polluted: %v", entries)
	}

	// Resolving from a nested real subdirectory finds the canonical binding.
	resolvedJSON := f.cli(0, "", "resolve-worktree", "--cwd", nested)
	var got struct {
		CWD              string `json:"cwd"`
		Project          string `json:"project"`
		InstructionsPath string `json:"instructions_path"`
		SkillsRoot       string `json:"skills_root"`
	}
	if err := json.Unmarshal([]byte(resolvedJSON), &got); err != nil {
		t.Fatal(err)
	}
	canonRepo, err := filepath.EvalSymlinks(realRepo)
	if err != nil {
		t.Fatal(err)
	}
	canonInst, err := filepath.EvalSymlinks(instPath)
	if err != nil {
		t.Fatal(err)
	}
	canonSkills, err := filepath.EvalSymlinks(skillsDir)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, got.CWD, canonRepo)
	equal(t, got.Project, "ops")
	equal(t, got.InstructionsPath, canonInst)
	equal(t, got.SkillsRoot, canonSkills)

	// Unbinding via symlink path removes the binding.
	f.cli(0, "", "bind-worktree", "--unbind", "--cwd", symlinkWT)
	f.cli(1, "", "resolve-worktree", "--cwd", nested)
}

func TestExplicitRepoDirAndDarwinNoScan(t *testing.T) {
	f := setup(t)
	customParent := filepath.Join(f.root, "custom-workspace")
	customRepo := filepath.Join(customParent, "my-config-clone")
	mustGit(t, "", "clone", "-q", f.bare, customRepo)
	mustGit(t, customRepo, "remote", "set-url", "origin", "https://github.com/"+repoName+".git")

	// macOS default scope never scans /home/* or $HOME; it only checks cwd when no explicit root is given.
	darwinScope, err := repoSearchScopeFor("darwin", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(darwinScope.roots) != 0 || !darwinScope.checkCWD {
		t.Fatalf("expected empty roots and checkCWD=true on darwin, got %+v", darwinScope)
	}
	if got := findLocalRepos(repoName, darwinScope, filepath.Join(customRepo, "projects")); len(got) != 1 || got[0] != customRepo {
		t.Fatalf("expected cwd walk-up to find %s, got %v", customRepo, got)
	}
	if got := findLocalRepos(repoName, darwinScope, f.root); len(got) != 0 {
		t.Fatalf("expected no scan outside cwd on darwin, got %v", got)
	}

	// Explicit PROJECTS_CORE2_REPO_ROOT searches the specified root without recursing into sibling git repos.
	siblingRepo := filepath.Join(customParent, "sibling-repo")
	mustGit(t, "", "clone", "-q", f.bare, siblingRepo)
	nestedInsideSibling := filepath.Join(siblingRepo, "project-settings")
	mustGit(t, "", "clone", "-q", f.bare, nestedInsideSibling)
	mustGit(t, nestedInsideSibling, "remote", "set-url", "origin", "https://github.com/"+repoName+".git")

	envScope, err := repoSearchScopeFor("darwin", customParent, "")
	if err != nil {
		t.Fatal(err)
	}
	if envScope.checkCWD {
		t.Fatalf("expected checkCWD=false when explicit env root is set")
	}
	if got := findLocalRepos(repoName, envScope, customRepo); len(got) != 0 {
		t.Fatalf("expected sibling git repo internals not to be scanned, got %v", got)
	}

	// CLI --repo-dir on init persists repo-dir so later reflect/instructions-unchanged work without scanning.
	t.Setenv("PROJECTS_CORE2_REPO_ROOT", "")
	t.Setenv("PROJECTS_CORE_REPO_ROOT", "")

	// Invalid explicit --repo-dir fails fast instead of falling back.
	f.cli(1, "", "init", "--repo", repoName, "--project", leaf, "--repo-dir", f.root)

	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--repo-dir", customRepo)
	equal(t, strings.TrimSpace(read(t, f.state+"/repo-dir")), customRepo)

	// Run reflect from an unrelated working directory; saved repo-dir resolves directly without env or scanning.
	unrelatedDir := filepath.Join(f.root, "unrelated")
	if err := os.MkdirAll(unrelatedDir, 0700); err != nil {
		t.Fatal(err)
	}
	runIn := func(dir string, code int, args ...string) string {
		t.Helper()
		cmd := exec.Command(f.bin, args...)
		cmd.Dir = dir
		var detail strings.Builder
		cmd.Stderr = &detail
		out, err := cmd.Output()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
			t.Fatalf("%v: %v, %s, %s", args, err, out, detail.String())
		}
		return string(out)
	}
	out := runIn(unrelatedDir, 0, "reflect")
	if !strings.HasPrefix(out, "反映 ") || strings.Contains(out, "失敗:") {
		t.Fatalf("unexpected reflect output: %q", out)
	}
	if exists(filepath.Join(f.root, "projects-core2", "project-settings")) {
		t.Fatalf("expected saved repo-dir to be used without cloning into TMPDIR cache")
	}

	// init --remove removes saved repo-dir.
	f.cli(0, "", "init", "--remove")
	absent(t, f.state+"/repo-dir")
}
