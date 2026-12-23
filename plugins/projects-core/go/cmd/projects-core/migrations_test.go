package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInitReflectMigrationRequest(t *testing.T) {
	f := setup(t)
	if err := os.Remove(f.seed + "/projects-core.json"); err != nil {
		t.Fatal(err)
	}
	sha := f.commit("legacy")
	f.init(leaf)
	f.cli(0, "", "reflect")
	out := f.cli(0, "", "init", "--reflect", "--repo", repoName, "--project", leaf, "--current", f.state+"/next.md")
	line, request, _ := strings.Cut(out, "\n")
	equal(t, line, "反映 変わりなし "+sha+"（設定移行を依頼した）")
	if !strings.Contains(request, "projects-core verify") {
		t.Fatal(request)
	}
	skill := read(t, "../../../skills/config-sync/SKILL.md")
	init, hourly, _ := strings.Cut(skill, "## 毎時の反映")
	if !strings.Contains(init, "「毎時の反映」の手順2") || !strings.Contains(hourly, "2行目以降") {
		t.Fatal("initial setup must follow the hourly instructions for multiline output")
	}
}

func TestLegacyRepoWithoutProjectsCoreJSON(t *testing.T) {
	f := setup(t)
	// Remove projects-core.json so the repository starts in legacy (schemaVersion 1) state,
	// and also place unrelated AGENTS.claude.md files to prove legacy mode ignores them.
	if err := os.Remove(f.seed + "/projects-core.json"); err != nil {
		t.Fatal(err)
	}
	put(t, f.seed+"/AGENTS.claude.md", "旧来では読まないClaude\n")
	put(t, f.seed+"/"+leaf+"/AGENTS.claude.md", "旧来では読まない個別Claude\n")
	put(t, f.seed+"/projects/claude-only/AGENTS.claude.md", "Claude専用のみ\n")
	f.commit("legacy layout without projects-core.json")
	mustGit(t, f.clone, "fetch", "origin", "main")
	_ = os.Remove(f.clone + "/projects-core.json")
	put(t, f.clone+"/AGENTS.claude.md", "旧来では読まないClaude\n")
	put(t, f.clone+"/projects/claude-only/AGENTS.claude.md", "Claude専用のみ\n")

	// 1. init succeeds for AGENTS.md project and fails cleanly for claude-only project in v1 mode.
	f.cli(1, "", "init", "--repo", repoName, "--project", "projects/claude-only")
	f.init(leaf)

	// 2. instruction-size exits 0 on legacy repo and ignores AGENTS.claude.md.
	size := f.cli(0, "", "instruction-size", "--repo", repoName)
	if strings.Contains(size, "claude-only") {
		t.Fatalf("v1 instruction-size must ignore AGENTS.claude.md, got:\n%s", size)
	}

	// 3. First reflect sends normal instruction update in v1 mode (AGENTS.md only).
	sha := mustGit(t, f.bare, "rev-parse", "--short=7", "main")
	out := f.cli(0, "", "reflect")
	if !strings.HasPrefix(out, "反映 "+sha+"（依頼した）\n") || !strings.Contains(out, "update_project_settings") {
		t.Fatalf("expected normal v1 instruction update first, got:\n%s", out)
	}
	next := read(t, f.state+"/next.md")
	if strings.Contains(next, "旧来では読まない") || strings.Contains(next, "AGENTS.claude.md") {
		t.Fatalf("v1 mode must not include AGENTS.claude.md:\n%s", next)
	}

	// 4. Once current.md matches v1 instructions, instructions-unchanged returns 変わった
	//    so hourly runs trigger reflect once to deliver the migration repair request.
	put(t, f.state+"/current.md", next)
	equal(t, f.cli(0, "", "instructions-unchanged"), "変わった\n")

	migOut := f.cli(0, "", "reflect")
	if !strings.HasPrefix(migOut, "反映 変わりなし "+sha+"（設定移行を依頼した）\n") {
		t.Fatalf("expected migration notice output, got:\n%s", migOut)
	}
	if !strings.Contains(migOut, "schema-v2-claude-instructions") || !strings.Contains(migOut, "projects-core.json") {
		t.Fatalf("migration notice missing rule details:\n%s", migOut)
	}

	// 5. After sending once, instructions-unchanged returns 変わりなし and reflect stays quiet within cooldown.
	equal(t, f.cli(0, "", "instructions-unchanged"), "変わりなし\n")
	equal(t, f.cli(0, "", "reflect"), "反映 変わりなし "+sha+"\n")

	// 6. Aging the notice past 7 days triggers a single reminder again.
	noticePath := filepath.Join(f.state, migrationNoticeFile)
	var st migrationNoticeState
	if err := json.Unmarshal([]byte(read(t, noticePath)), &st); err != nil {
		t.Fatal(err)
	}
	e := st.Entries["schema-v2-claude-instructions"]
	e.NotifiedAt = time.Now().UTC().Add(-8 * 24 * time.Hour)
	st.Entries["schema-v2-claude-instructions"] = e
	b, _ := json.Marshal(st)
	put(t, noticePath, string(b))

	equal(t, f.cli(0, "", "instructions-unchanged"), "変わった\n")
	if remind := f.cli(0, "", "reflect"); !strings.HasPrefix(remind, "反映 変わりなし "+sha+"（設定移行を依頼した）\n") {
		t.Fatalf("expected reminder after cooldown, got:\n%s", remind)
	}

	// 7. Adding projects-core.json (schemaVersion 2) activates AGENTS.claude.md and clears migration state.
	put(t, f.seed+"/projects-core.json", "{\n  \"schemaVersion\": 2\n}\n")
	sha2 := f.commit("migrate to schemaVersion 2")
	mustGit(t, f.clone, "fetch", "origin", "main")
	out2 := f.cli(0, "", "reflect")
	if !strings.HasPrefix(out2, "反映 "+sha2+"（依頼した）\n") {
		t.Fatalf("expected v2 instruction update after migration, got:\n%s", out2)
	}
	absent(t, noticePath)
	next2 := read(t, f.state+"/next.md")
	if !strings.Contains(next2, "旧来では読まないClaude") || !strings.Contains(next2, "旧来では読まない個別Claude") {
		t.Fatalf("expected v2 to include AGENTS.claude.md:\n%s", next2)
	}
	put(t, f.state+"/current.md", next2)
	equal(t, f.cli(0, "", "instructions-unchanged"), "変わりなし\n")
	equal(t, f.cli(0, "", "reflect"), "反映 変わりなし "+sha2+"\n")
}

func TestCheckConfigSubcommand(t *testing.T) {
	f := setup(t)

	// v2 config passes strict check.
	outV2 := f.cli(0, "", "check-config", "--strict")
	if !strings.Contains(outV2, "最新 (schemaVersion 2)") {
		t.Fatalf("unexpected v2 check-config output: %q", outV2)
	}
	jsonV2 := f.cli(0, "", "check-config", "--json")
	var parsed struct {
		SchemaVersion int                      `json:"schemaVersion"`
		HasConfigFile bool                     `json:"hasConfigFile"`
		Findings      []configMigrationFinding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(jsonV2), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.SchemaVersion != 2 || !parsed.HasConfigFile || len(parsed.Findings) != 0 {
		t.Fatalf("unexpected v2 json: %+v", parsed)
	}

	// Missing projects-core.json reports warning (exit 0 default, exit 1 with --strict).
	if err := os.Remove(f.clone + "/projects-core.json"); err != nil {
		t.Fatal(err)
	}
	outV1 := f.cli(0, "", "check-config")
	if !strings.Contains(outV1, "schema-v2-claude-instructions") {
		t.Fatalf("expected migration warning in v1 check-config, got: %q", outV1)
	}
	f.cli(1, "", "check-config", "--strict")

	// Invalid / future schemaVersion fails cleanly.
	put(t, f.clone+"/projects-core.json", `{"schemaVersion": 99}`)
	f.cli(1, "", "check-config")
	put(t, f.clone+"/projects-core.json", `{broken`)
	f.cli(1, "", "check-config")
}

func TestBlockingMigrationRuleInCommonRegistry(t *testing.T) {
	f := setup(t)
	f.init(leaf)

	blocked := true
	origRules := activeMigrationRules
	activeMigrationRules = []configMigrationRule{
		{
			ID:       "test-blocking-migration",
			Title:    "テスト用の必須移行",
			Blocking: true,
			Detect: func(ctx configCheckContext) (string, string, bool, error) {
				if !blocked {
					return "", "", false, nil
				}
				return "旧形式の必須項目が未対応です。", "設定リポジトリを更新してください。", true, nil
			},
		},
	}
	t.Cleanup(func() { activeMigrationRules = origRules })

	s := state{dir: f.state, repo: repoName, project: leaf, repoDir: f.clone}
	sha := mustGit(t, f.bare, "rev-parse", "--short=7", "main")

	// First reflect holds instruction reflection and emits blocking migration request.
	out1, err := s.reflect()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out1, "反映 "+sha+" 設定移行待ち（依頼した）\n") || !strings.Contains(out1, "test-blocking-migration") {
		t.Fatalf("unexpected blocking reflect output:\n%s", out1)
	}
	absent(t, filepath.Join(f.state, "requested"))

	// Second reflect within cooldown reports already requested without resending.
	out2, err := s.reflect()
	if err != nil {
		t.Fatal(err)
	}
	equal(t, out2, "反映 "+sha+" 設定移行待ち（依頼済み）")

	// Once resolved, migration notice state is pruned and normal reflection resumes.
	blocked = false
	out3, err := s.reflect()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out3, "反映 "+sha+"（依頼した）\n") || !strings.Contains(out3, "update_project_settings") {
		t.Fatalf("expected normal reflection after blocking rule resolved, got:\n%s", out3)
	}
	absent(t, filepath.Join(f.state, migrationNoticeFile))
}
