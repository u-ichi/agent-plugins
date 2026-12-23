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
)

type fixture struct {
	t                                   *testing.T
	root, bare, seed, clone, state, bin string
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

const repoName = "u-ichi/claude-projects-config"
const leaf = "projects/g/p"

func setup(t *testing.T) fixture {
	t.Helper()
	r := t.TempDir()
	f := fixture{t: t, root: r, bare: r + "/origin.git", seed: r + "/seed", state: r + "/state", clone: r + "/homes/b/claude-projects-config", bin: r + "/cli"}
	cmd := exec.Command("go", "build", "-o", f.bin, ".")
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%v: %s", e, b)
	}
	t.Setenv("HOME", r+"/home")
	t.Setenv("TMPDIR", r)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("PROJECTS_CORE_DIR", f.state)
	t.Setenv("PROJECTS_CORE_REPO_ROOT", r+"/homes")
	real, e := exec.LookPath("git")
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("REAL_GIT", real)
	t.Setenv("BARE", f.bare)
	wrapper := r + "/bin/git"
	put(t, wrapper, `#!/bin/sh
case "$1" in
 fetch|clone) exec "$REAL_GIT" -c "url.file://$BARE.insteadOf=https://github.com/u-ichi/claude-projects-config.git" -c "url.file://$BARE.insteadOf=git@github.com:U-ICHI/Claude-Projects-Config" -c "url.file://$BARE.insteadOf=ssh://git@GitHub.com/U-Ichi/CLAUDE-PROJECTS-CONFIG.git" -c "url.file://$BARE.insteadOf=https://github.com/U-ICHI/CLAUDE-PROJECTS-CONFIG" "$@" ;;
 *) exec "$REAL_GIT" "$@" ;;
esac
`)
	if err := os.Chmod(wrapper, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(wrapper)+":"+os.Getenv("PATH"))
	mustGit(t, "", "init", "-q", "--bare", "-b", "main", f.bare)
	put(t, f.seed+"/projects-core.json", "{\n  \"schemaVersion\": 2\n}\n")
	put(t, f.seed+"/AGENTS.md", "全体\n")
	put(t, f.seed+"/projects/g/AGENTS.md", "group")
	put(t, f.seed+"/"+leaf+"/AGENTS.md", "個別\n")
	put(t, f.seed+"/projects/p/AGENTS.md", "direct")
	f.commit("instructions")
	mustGit(t, "", "clone", "-q", f.bare, f.clone)
	mustGit(t, f.clone, "remote", "set-url", "origin", "git@github.com:U-ICHI/Claude-Projects-Config")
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

func TestInitReflectFetchFailure(t *testing.T) {
	f := setup(t)
	wrapper := f.root + "/bin/git"
	put(t, wrapper, strings.Replace(read(t, wrapper), `case "$1" in`, `if [ "$1" = fetch ] && [ -f "$PROJECTS_CORE_DIR/project-dir" ]; then
    exit 1
fi
case "$1" in`, 1))
	f.cli(1, "", "init", "--reflect", "--repo", repoName, "--project", leaf)
	equal(t, read(t, f.state+"/project-dir"), leaf+"\n")
	if out := f.cli(0, "", "reflect"); !strings.HasPrefix(out, "失敗:") {
		t.Fatal(out)
	}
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
	os.Remove(f.state + "/requested") // reflect just requested this sha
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
	prefix := "失敗: projects-core instructions-unchanged が止まった（missing: "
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
	equal(t, read(t, f.state+"/current.md"), "keep")

	f.init(leaf)
	previous := f.state + "/previous.md"
	put(t, previous, "前の指示\n")
	relative, err := filepath.Rel(f.clone, f.state)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROJECTS_CORE_DIR", relative)
	equal(t, f.cli(0, "", "init", "--remove"), "直前の指示: "+previous+"\n切り替え前: "+f.state+"/before-init.md\n")
	absent(t, f.state+"/repo")
	absent(t, f.state+"/project-dir")
	equal(t, read(t, previous), "前の指示\n")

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
	body := strings.Repeat("文", 16000-len([]rune(rest))-2) + "𠮷"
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
	body := strings.Repeat("文", 16000-len([]rune(rest))-2) + "𠮷"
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
	wrong := f.root + "/homes/a/claude-projects-config"
	mustGit(t, "", "clone", "-q", f.bare, wrong)
	mustGit(t, wrong, "remote", "set-url", "origin", "https://github.com/other/claude-projects-config.git")
	mustGit(t, wrong, "update-ref", "-d", "refs/remotes/origin/main")
	f.init(leaf)
	// A later matching clone lacks the requested revision, so success proves lexical selection.
	last := f.root + "/homes/c/claude-projects-config"
	mustGit(t, "", "clone", "-q", f.bare, last)
	mustGit(t, last, "remote", "set-url", "origin", "ssh://git@GitHub.com/U-Ichi/CLAUDE-PROJECTS-CONFIG.git")
	mustGit(t, last, "update-ref", "-d", "refs/remotes/origin/main")
	f.init(leaf)
	cache := f.root + "/projects-core/claude-projects-config"
	mustGit(t, "", "clone", "-q", f.bare, cache)
	mustGit(t, cache, "remote", "set-url", "origin", "https://github.com/other/claude-projects-config")
	t.Setenv("PROJECTS_CORE_REPO_ROOT", f.root+"/homes/a")
	f.init(leaf)
	equal(t, mustGit(t, cache, "remote", "get-url", "origin"), "https://github.com/"+repoName+".git")
	put(t, cache+"/keep", "ok")
	mustGit(t, cache, "remote", "set-url", "origin", "https://github.com/U-ICHI/CLAUDE-PROJECTS-CONFIG")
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
		n := len([]rune(want))
		line := fmt.Sprintf("projects/p: %d / 16000 文字（残り %d） OK\n", n, 16000-n)
		if !strings.Contains(size, line) {
			t.Fatalf("got %q; want line %q", size, line)
		}
	}
}

func TestExplicitRepoDirAndDarwinNoScan(t *testing.T) {
	f := setup(t)
	customRepo := filepath.Join(f.root, "custom-workspace", "my-config-clone")
	mustGit(t, "", "clone", "-q", f.bare, customRepo)
	mustGit(t, customRepo, "remote", "set-url", "origin", "https://github.com/"+repoName+".git")

	darwinScope, err := repoSearchScopeFor("darwin", "")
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

	t.Setenv("PROJECTS_CORE_REPO_ROOT", "")
	f.cli(1, "", "init", "--repo", repoName, "--project", leaf, "--repo-dir", f.root)
	f.cli(0, "", "init", "--repo", repoName, "--project", leaf, "--repo-dir", customRepo)
	equal(t, strings.TrimSpace(read(t, f.state+"/repo-dir")), customRepo)

	unrelatedDir := filepath.Join(f.root, "unrelated")
	if err := os.MkdirAll(unrelatedDir, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(f.bin, "reflect")
	cmd.Dir = unrelatedDir
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "反映 ") || strings.Contains(string(out), "失敗:") {
		t.Fatalf("unexpected reflect result: %v, %q", err, out)
	}
	if exists(filepath.Join(f.root, "projects-core", "claude-projects-config")) {
		t.Fatalf("expected saved repo-dir to be used without cloning into TMPDIR cache")
	}

	f.cli(0, "", "init", "--remove")
	absent(t, f.state+"/repo-dir")
}

func TestClaudeSpecificInstructions(t *testing.T) {
	f := setup(t)
	put(t, f.seed+"/AGENTS.claude.md", "全体Claude\n")
	put(t, f.seed+"/AGENTS.orca.md", "全体Orca\n")
	put(t, f.seed+"/projects/g/AGENTS.claude.md", "groupClaude\n")
	put(t, f.seed+"/"+leaf+"/AGENTS.claude.md", "個別Claude\n")
	put(t, f.seed+"/"+leaf+"/AGENTS.t3.md", "個別T3\n")
	put(t, f.seed+"/projects/claude-only/AGENTS.claude.md", "Claude専用のみ\n")
	f.commit("add claude-specific instructions")
	mustGit(t, f.clone, "fetch", "origin", "main")

	f.expect(
		leaf,
		"全体\n\n全体Claude\n\ngroup\ngroupClaude\n\n個別\n\n個別Claude\n\n",
		"AGENTS.md + AGENTS.claude.md + projects/g/AGENTS.md + projects/g/AGENTS.claude.md + projects/g/p/AGENTS.md + projects/g/p/AGENTS.claude.md",
	)
	f.expect(
		"projects/claude-only",
		"全体\n\n全体Claude\n\nClaude専用のみ\n\n",
		"AGENTS.md + AGENTS.claude.md + projects/claude-only/AGENTS.claude.md",
	)

	put(t, f.clone+"/AGENTS.claude.md", "全体Claude\n")
	put(t, f.clone+"/projects/p/AGENTS.claude.md", "directClaude\n")
	put(t, f.clone+"/projects/claude-only/AGENTS.claude.md", "Claude専用のみ\n")
	size := f.cli(0, "", "instruction-size", "--repo", repoName)
	if strings.Count(size, "projects/p:") != 1 {
		t.Fatalf("expected projects/p once in instruction-size, got:\n%s", size)
	}
	if strings.Count(size, "projects/claude-only:") != 1 {
		t.Fatalf("expected projects/claude-only once in instruction-size, got:\n%s", size)
	}
}

func TestVerifyAndInitReflect(t *testing.T) {
	f := setup(t)
	out := f.cli(0, "", "verify", "--repo-dir", f.clone)
	if !strings.Contains(out, "projects/p:") || !strings.Contains(out, "設定構成: 最新 (schemaVersion 2)") {
		t.Fatalf("unexpected verify output:\n%s", out)
	}

	// Oversized instructions fail verify with exit code 1.
	orig := read(t, f.clone+"/projects/p/AGENTS.md")
	put(t, f.clone+"/projects/p/AGENTS.md", strings.Repeat("文", 16005))
	if bad := f.cli(1, "", "verify", "--repo-dir", f.clone); !strings.Contains(bad, "上限超え") {
		t.Fatalf("expected oversize failure in verify, got:\n%s", bad)
	}
	put(t, f.clone+"/projects/p/AGENTS.md", orig)

	// Missing projects-core.json fails strict check inside verify with exit code 1.
	if err := os.Remove(f.clone + "/projects-core.json"); err != nil {
		t.Fatal(err)
	}
	if bad := f.cli(1, "", "verify", "--repo-dir", f.clone); !strings.Contains(bad, "schema-v2-claude-instructions") {
		t.Fatalf("expected strict config failure in verify, got:\n%s", bad)
	}

	// init --reflect initializes and outputs reflect request in one call.
	sha := mustGit(t, f.bare, "rev-parse", "--short=7", "main")
	initOut := f.cli(0, "", "init", "--reflect", "--repo", repoName, "--project", leaf)
	if !strings.HasPrefix(initOut, "反映 "+sha+"（依頼した）\n") || !strings.Contains(initOut, "update_project_settings") {
		t.Fatalf("unexpected init --reflect output:\n%s", initOut)
	}
	f.cli(2, "", "init", "--remove", "--reflect")
}
