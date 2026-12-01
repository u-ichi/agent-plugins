package reflect_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReflect(t *testing.T) {
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	bin := filepath.Join(t.TempDir(), "prtool")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/prtool").CombinedOutput(); err != nil {
		t.Fatalf("build prtool: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		name string
		test func(reflectFixture)
	}{
		{"skill_only_change_moves_applied_sha_without_asking", testSkillOnlyChange},
		{"changed_instructions_are_asked_once_in_one_message", testChangedInstructionsAskedOnce},
		{"unreadable_reply_sends_full_text_in_parts_once", testUnreadableReply},
		{"reply_with_same_content_under_another_sha_is_recorded", testSameContentUnderAnotherSHA},
		{"over_limit_is_notified_only_once_per_sha", testOverLimitNotifiedOnce},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.test(newFixture(t, bin))
		})
	}
}

type reflectFixture struct {
	t                                     *testing.T
	bin, work, origin, root, sync, outbox string
}

func newFixture(t *testing.T, bin string) reflectFixture {
	t.Helper()
	dir := t.TempDir()
	f := reflectFixture{
		t: t, bin: bin, work: filepath.Join(dir, "work"),
		root: filepath.Join(dir, "home"), sync: filepath.Join(dir, "config-sync"),
		outbox: filepath.Join(dir, "outbox", "config-sync.md"),
	}
	git(t, dir, "init", "-q", "-b", "main", f.work)
	git(t, f.work, "config", "user.email", "test@example.invalid")
	git(t, f.work, "config", "user.name", "Test")
	must(t, os.Mkdir(filepath.Join(f.work, "projects"), 0755))
	f.commit("common.md", "## 目指すこと\n\n本文\n", false)
	f.commit("projects/dashboard.md", "## このプロジェクト\n\n本文\n", false)
	f.origin = filepath.Join(dir, "origin")
	git(t, dir, "clone", "-q", "--bare", f.work, f.origin)
	must(t, os.Mkdir(f.root, 0755))
	git(t, dir, "clone", "-q", f.origin, filepath.Join(f.root, "claude-projects-config"))
	must(t, os.Mkdir(f.sync, 0755))
	applied := f.mainSHA()
	write(t, filepath.Join(f.sync, "applied-sha"), applied)
	common := git(t, f.work, "show", applied+":common.md")
	project := git(t, f.work, "show", applied+":projects/dashboard.md")
	write(t, filepath.Join(f.sync, "current.md"), common+"\n\n"+project+"\n\n原文: u-ichi/claude-projects-config@"+
		applied+"（common.md + projects/dashboard.md）")
	return f
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, value string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(value), 0644))
}

func read(t *testing.T, path string) string {
	t.Helper()
	bytes, err := os.ReadFile(path)
	must(t, err)
	return string(bytes)
}

func equal[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func contains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("%q does not contain %q", text, want)
	}
}

func excludes(t *testing.T, text, unwanted string) {
	t.Helper()
	if strings.Contains(text, unwanted) {
		t.Errorf("%q contains %q", text, unwanted)
	}
}

func (f reflectFixture) commit(name, value string, appendToFile bool) {
	f.t.Helper()
	path := filepath.Join(f.work, name)
	if appendToFile {
		value = read(f.t, path) + value
	}
	write(f.t, path, value)
	git(f.t, f.work, "add", "-A")
	git(f.t, f.work, "commit", "-q", "-m", "change "+name)
	if f.origin != "" {
		git(f.t, f.origin, "fetch", "-q", f.work, "main:main")
	}
}

func (f reflectFixture) mainSHA() string {
	f.t.Helper()
	return git(f.t, f.work, "rev-parse", "--short=7", "HEAD")
}

func (f reflectFixture) run(want string) {
	f.t.Helper()
	cmd := exec.Command(f.bin, "reflect")
	cmd.Env = append(os.Environ(), "CONFIG_SYNC_DIR="+f.sync, "HOURLY_OUTBOX="+f.outbox, "HOURLY_GATE_REPO_ROOT="+f.root)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			f.t.Fatalf("reflect: %v\n%s", err, exit.Stderr)
		}
		f.t.Fatal(err)
	}
	equal(f.t, strings.TrimSpace(string(out)), want)
}

func testSkillOnlyChange(f reflectFixture) {
	t := f.t
	applied := f.mainSHA()
	must(t, os.Mkdir(filepath.Join(f.work, "plugins"), 0755))
	f.commit("plugins/skill.md", "手順\n", false)
	f.run("反映 変わりなし")
	equal(t, read(t, filepath.Join(f.sync, "applied-sha")), f.mainSHA())
	checkout := filepath.Join(f.root, "claude-projects-config")
	equal(t, git(t, checkout, "rev-parse", "--short=7", "origin/main"), f.mainSHA())
	equal(t, git(t, checkout, "rev-parse", "--short=7", "HEAD"), applied)
	_, err := os.Stat(f.outbox)
	equal(t, errors.Is(err, os.ErrNotExist), true)
}

func testChangedInstructionsAskedOnce(f reflectFixture) {
	t := f.t
	f.commit("common.md", "足した行\n", true)
	sha := f.mainSHA()
	f.run("反映 " + sha + "（依頼した）")
	outbox := read(t, f.outbox)
	equal(t, strings.Count(outbox, "宛先：coordinator"), 1)
	contains(t, outbox, "next.md")
	equal(t, strings.HasSuffix(read(t, filepath.Join(f.sync, "next.md")), "@"+sha+"（common.md + projects/dashboard.md）"), true)
	f.run("反映 " + sha + "（返事待ち）")
	equal(t, strings.Count(read(t, f.outbox), "宛先：coordinator"), 1)
}

func testUnreadableReply(f reflectFixture) {
	t := f.t
	f.commit("common.md", strings.Repeat("足した行\n", 400), true)
	sha := f.mainSHA()
	f.run("反映 " + sha + "（依頼した）")
	watch := filepath.Join(f.sync, "watch.md")
	write(t, watch, read(t, watch)+"\n## コーディネーターの指示\n\n- 10/31 15:20 JST next.md を読めなかった\n")
	f.run("反映 " + sha + "（全文で依頼した）")
	outbox := read(t, f.outbox)
	contains(t, outbox, "全文 1/")
	contains(t, outbox, "update_project_settings をご自身で呼んでください。(2)")
	for _, message := range strings.Split(outbox, "\n---\n") {
		if count := utf8.RuneCountInString(message); count > 2000 {
			t.Errorf("outbox message has %d characters, want at most 2000", count)
		}
	}
	excludes(t, read(t, watch), "読めなかった")
	f.run("反映 " + sha + "（返事待ち）")
	equal(t, read(t, f.outbox), outbox)
}

func testSameContentUnderAnotherSHA(f reflectFixture) {
	t := f.t
	f.commit("common.md", "足した行\n", true)
	replaced := f.mainSHA()
	must(t, os.Mkdir(filepath.Join(f.work, "plugins"), 0755))
	f.commit("plugins/skill.md", "手順\n", false)
	watch := filepath.Join(f.sync, "watch.md")
	write(t, watch, "## コーディネーターの指示\n\n- 10/31 14:20 JST 置き換えました。"+
		"原文: u-ichi/claude-projects-config@"+replaced+"（common.md + projects/dashboard.md）\n")
	sha := f.mainSHA()
	f.run("反映 " + sha + "（反映済みを記録）")
	equal(t, read(t, filepath.Join(f.sync, "applied-sha")), sha)
	excludes(t, read(t, watch), replaced)
	f.run("反映 変わりなし")
	_, err := os.Stat(f.outbox)
	equal(t, errors.Is(err, os.ErrNotExist), true)
}

func testOverLimitNotifiedOnce(f reflectFixture) {
	t := f.t
	f.commit("common.md", strings.Repeat("あ", 6000)+"\n", true)
	f.run("反映 上限超え")
	first := read(t, f.outbox)
	equal(t, strings.Count(first, "宛先：coordinator"), 1)
	contains(t, first, "rule-authoring")
	f.run("反映 上限超え")
	equal(t, strings.Count(read(t, f.outbox), "宛先：coordinator"), 1)
}
