package service_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/u-ichi/orca-projects/internal/binding"
	"github.com/u-ichi/orca-projects/internal/orcacli"
	"github.com/u-ichi/orca-projects/internal/service"
	"github.com/u-ichi/orca-projects/internal/store"
)

type testHarness struct {
	svc        *service.Service
	storeRoot  string
	botsDir    string
	reposRoot  string
	configRepo string
	targetRepo string
	orcaState  string
	orcaLog    string
	now        time.Time
}

func setupHarness(t *testing.T) *testHarness {
	t.Helper()
	tmp := t.TempDir()
	storeRoot := filepath.Join(tmp, "store")
	botsDir := filepath.Join(tmp, "bots")
	reposRoot := filepath.Join(tmp, "projects")
	orcaState := filepath.Join(tmp, "mock-orca-state.json")
	orcaLog := filepath.Join(tmp, "mock-orca-calls.jsonl")

	t.Setenv("ORCA_PROJECTS_DIR", storeRoot)
	t.Setenv("PROJECTS_CORE2_BINDINGS_DIR", "")
	t.Setenv("ORCA_BOTS_DIR", botsDir)
	t.Setenv("ORCA_PROJECTS_REPOS_ROOT", reposRoot)

	if err := os.MkdirAll(filepath.Join(botsDir, "coordinator"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(reposRoot, 0755); err != nil {
		t.Fatal(err)
	}

	// Create mock config repo with plugins/thread-conduct/skills/coordinator-rules/SKILL.md.
	configRepo := filepath.Join(reposRoot, "projects-core-config")
	skillFile := filepath.Join(configRepo, "plugins", "thread-conduct", "skills", "coordinator-rules", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("---\nname: coordinator-rules\ndescription: test\n---\n# Coordinator Rules\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create a real local git repository as targetRepo ("tazuna") to verify isolated worktree cloning.
	targetRepo := filepath.Join(reposRoot, "tazuna")
	if err := os.MkdirAll(targetRepo, 0755); err != nil {
		t.Fatal(err)
	}
	runCmd(t, targetRepo, "git", "init", "-b", "main")
	runCmd(t, targetRepo, "git", "config", "user.email", "test@example.com")
	runCmd(t, targetRepo, "git", "config", "user.name", "Test")
	runCmd(t, targetRepo, "git", "remote", "add", "origin", "https://github.com/u-ichi/tazuna.git")
	if err := os.WriteFile(filepath.Join(targetRepo, "README.md"), []byte("# tazuna\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, targetRepo, "git", "add", "README.md")
	runCmd(t, targetRepo, "git", "commit", "-m", "initial")

	// Write mock orca CLI script in Python3 for accurate JSON output and body-file capture.
	if err := os.WriteFile(orcaState, []byte(`{"agents":[],"automations":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	mockBin := filepath.Join(tmp, "mock-orca")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import json, os, sys, uuid

STATE_PATH = %q
LOG_PATH = %q

args = sys.argv[1:]
entry = {"args": args}
if "--body-file" in args:
    idx = args.index("--body-file")
    if idx + 1 < len(args) and os.path.exists(args[idx + 1]):
        with open(args[idx + 1], "r", encoding="utf-8") as bf:
            entry["body"] = bf.read()
with open(LOG_PATH, "a", encoding="utf-8") as lf:
    lf.write(json.dumps(entry, ensure_ascii=False) + "\n")

with open(STATE_PATH, "r", encoding="utf-8") as sf:
    state = json.load(sf)

def save_state():
    with open(STATE_PATH, "w", encoding="utf-8") as sf:
        json.dump(state, sf)

if args[:2] == ["agent", "launch"]:
    agent = args[args.index("--agent") + 1]
    wt = args[args.index("--worktree") + 1] if "--worktree" in args else ""
    prompt = args[args.index("--prompt") + 1] if "--prompt" in args else ""
    sid = "sess-" + agent + "-" + uuid.uuid4().hex[:8]
    st = "working" if prompt else "waiting"
    state["agents"].append({
        "orcaSessionId": sid,
        "kind": "chat",
        "agent": agent,
        "state": st,
        "worktreeId": wt,
        "title": agent,
        "lastAssistantMessage": "",
        "updatedAt": 1797200000000,
    })
    save_state()
    print(json.dumps({
        "ok": True,
        "result": {
            "orcaSessionId": sid,
            "outcome": {"kind": "chat", "handle": "orca_session_id:" + sid},
        }
    }))
elif args[:2] == ["chat", "rename"]:
    sid = args[args.index("--session") + 1]
    name = args[args.index("--name") + 1]
    for a in state["agents"]:
        if a["orcaSessionId"] == sid:
            a["title"] = name
    save_state()
    print(json.dumps({"ok": True, "result": {"session": sid, "name": name}}))
elif args[:2] == ["agent", "list"]:
    print(json.dumps({"ok": True, "result": {"agents": state["agents"]}}))
elif args[:2] == ["agent", "show"]:
    sid = args[2].replace("orca_session_id:", "")
    found = next((a for a in state["agents"] if a["orcaSessionId"] == sid), None)
    if not found:
        print(json.dumps({"ok": False, "error": {"message": "not found"}}))
        sys.exit(1)
    print(json.dumps({"ok": True, "result": found}))
elif args[:2] == ["agent", "read"]:
    sid = args[2].replace("orca_session_id:", "")
    found = next((a for a in state["agents"] if a["orcaSessionId"] == sid), None)
    st = found["state"] if found else "done"
    msg = found.get("lastAssistantMessage") or "ok"
    print(json.dumps({"ok": True, "result": {"state": st, "entries": [{"role": "assistant", "text": msg}]}}))
elif args[:2] == ["agent", "send"]:
    print(json.dumps({"ok": True, "result": {"request_id": "test_request"}}))
elif args[:2] == ["orchestration", "send"]:
    if os.getenv("TEST_MAIL_ERROR"):
        print(json.dumps({"ok": False, "error": {"code": os.getenv("TEST_MAIL_ERROR")}}))
        sys.exit(1)
    mid = "msg_" + uuid.uuid4().hex[:10]
    print(json.dumps({"ok": True, "result": {"id": mid}}))
elif args[:3] == ["bot", "tools", "add"]:
    print(json.dumps({"ok": True, "result": {"added": True}}))
elif args[:3] == ["bot", "look-around", "set"]:
    print(json.dumps({"ok": True, "result": {"change": "Look around turned off"}}))
elif args[:2] == ["bot", "chats"]:
    if len(args) >= 3 and args[2] == "open":
        cid = args[3]
        print(json.dumps({"ok": True, "result": {"opened": cid}}))
    else:
        print(json.dumps({"ok": True, "result": {"chats": [{"id": "chat_home_coord", "home": True, "closed": False}]}}))
elif args[:2] == ["worktree", "activate"]:
    wt = args[args.index("--worktree") + 1] if "--worktree" in args else ""
    print(json.dumps({"ok": True, "result": {"activated": wt}}))
elif args[:2] == ["automations", "list"]:
    print(json.dumps({"ok": True, "result": {"automations": state.get("automations", [])}}))
elif args[:2] == ["automations", "create"]:
    aid = "auto_" + uuid.uuid4().hex[:8]
    item = {
        "id": aid,
        "name": args[args.index("--name") + 1],
        "botName": args[args.index("--bot") + 1] if "--bot" in args else "",
        "trigger": args[args.index("--trigger") + 1] if "--trigger" in args else "",
        "precheck": args[args.index("--precheck") + 1] if "--precheck" in args else "",
        "prompt": args[args.index("--prompt") + 1] if "--prompt" in args else "",
        "enabled": "--disabled" not in args,
    }
    state.setdefault("automations", []).append(item)
    save_state()
    print(json.dumps({"ok": True, "result": {"id": aid, "automation": item}}))
elif args[:2] == ["automations", "edit"]:
    aid = args[2]
    for item in state.get("automations", []):
        if item["id"] == aid:
            if "--name" in args:
                item["name"] = args[args.index("--name") + 1]
            if "--trigger" in args:
                item["trigger"] = args[args.index("--trigger") + 1]
            if "--precheck" in args:
                item["precheck"] = args[args.index("--precheck") + 1]
            if "--prompt" in args:
                item["prompt"] = args[args.index("--prompt") + 1]
            if "--disabled" in args:
                item["enabled"] = False
            elif "--enabled" in args:
                item["enabled"] = True
    save_state()
    print(json.dumps({"ok": True, "result": {"id": aid}}))
elif args[:2] == ["agent", "models"]:
    ag = args[args.index("--agent") + 1] if "--agent" in args else "codex"
    defaults = {
        "claude": "claude-opus-5-5",
        "codex": "gpt-6.3-astra",
        "antigravity": "gemini-4-neon",
        "pi": "openai-codex/gpt-6-astra",
    }
    mid = defaults.get(ag, "default-model")
    print(json.dumps({"ok": True, "result": {"agent": ag, "models": [{"id": mid, "isDefault": True}]}}))
else:
    print(json.dumps({"ok": True, "result": {}}))
`, orcaState, orcaLog)
	if err := os.WriteFile(mockBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(storeRoot)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(st, orcacli.NewClient(mockBin))
	svc.OrcaBotsDir = botsDir
	svc.ProjectsRoot = reposRoot
	baseTime := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	h := &testHarness{
		svc:        svc,
		storeRoot:  storeRoot,
		botsDir:    botsDir,
		reposRoot:  reposRoot,
		configRepo: configRepo,
		targetRepo: targetRepo,
		orcaState:  orcaState,
		orcaLog:    orcaLog,
		now:        baseTime,
	}
	svc.Now = func() time.Time { return h.now }
	return h
}

func runCmd(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func (h *testHarness) readLogs(t *testing.T) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(h.orcaLog)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var rows []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, m)
	}
	return rows
}

func (h *testHarness) setLiveAgentState(t *testing.T, sessionID, state, lastMsg string) {
	t.Helper()
	raw, err := os.ReadFile(h.orcaState)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, a := range doc.Agents {
		if a["orcaSessionId"] == sessionID {
			a["state"] = state
			a["lastAssistantMessage"] = lastMsg
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.orcaState, out, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestFourAgentsCoordinatorAndThreads(t *testing.T) {
	h := setupHarness(t)
	ctx := context.Background()

	proj, err := h.svc.ProjectCreate(ctx, service.CreateProjectParams{
		Name:               "dashboard",
		Title:              "タスク管理",
		ConfigRepo:         "u-ichi/projects-core-config",
		ConfigProjectDir:   "projects/dashboard",
		ConfigRepoDir:      h.configRepo,
		BotName:            "coordinator",
		CoordinatorAgent:   "agy",
		DefaultThreadAgent: "codex",
		DefaultRepo:        "tazuna",
		Instructions:       "# 初期指示 v1\n原文: u-ichi/projects-core-config@1111111（AGENTS.md）\n",
		SHA:                "1111111",
		MCPServers: []store.MCPServerSpec{
			{Name: "orca-projects", Target: "orca-projects mcp"},
			{Name: "tazuna", Target: "https://tazuna.u-kt.com/mcp"},
		},
		RegisterBotTools: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if proj.URI != "orca://project/dashboard" {
		t.Fatalf("unexpected project URI: %s", proj.URI)
	}
	if proj.CoordinatorAgent != "antigravity" || proj.DefaultThreadAgent != "codex" {
		t.Fatalf("agent normalization mismatch: coord=%s thread=%s", proj.CoordinatorAgent, proj.DefaultThreadAgent)
	}

	// Verify skill sync and bot worktree binding.
	syncedSkill := filepath.Join(proj.SkillsRoot, "coordinator-rules", "SKILL.md")
	if _, err := os.Stat(syncedSkill); err != nil {
		t.Fatalf("expected synced skill at %s: %v", syncedSkill, err)
	}
	wantCoordinator, err := binding.CanonicalPath(h.svc.Store.CoordinatorBundleFile("dashboard"))
	if err != nil {
		t.Fatal(err)
	}
	botBind, err := binding.Lookup(h.storeRoot, filepath.Join(h.botsDir, "coordinator"))
	if err != nil || botBind == nil || botBind.InstructionsPath != wantCoordinator {
		t.Fatalf("expected bot directory binding to coordinator bundle: err=%v bind=%+v", err, botBind)
	}
	soulBytes, err := os.ReadFile(filepath.Join(h.botsDir, "coordinator", "SOUL.md"))
	if err != nil || !strings.Contains(string(soulBytes), "orca://project/dashboard") || !strings.Contains(string(soulBytes), "# Coordinator Rules") {
		t.Fatalf("expected bot SOUL.md prebundled coordinator context, got %q err=%v", string(soulBytes), err)
	}

	// Launch 4 threads, one for each required agent: claude, codex, agy (-> antigravity), pi.
	cases := []struct {
		input string
		want  string
	}{
		{"claude", "claude"},
		{"codex", "codex"},
		{"agy", "antigravity"},
		{"pi", "pi"},
	}
	for i, tc := range cases {
		th, err := h.svc.ThreadStart(ctx, service.StartThreadParams{
			Project:      "dashboard",
			Title:        fmt.Sprintf("Agent %s 検証 %d", tc.input, i),
			StatusPrefix: "[進行中]",
			Goal:         "4エージェントすべてで作業ツリー分離と指示紐付けが動く",
			Agent:        tc.input,
			Prompt:       "テストを実行する",
		})
		if err != nil {
			t.Fatalf("ThreadStart(%s): %v", tc.input, err)
		}
		if th.Agent != tc.want {
			t.Fatalf("thread agent = %q, want %q", th.Agent, tc.want)
		}
		if !strings.HasPrefix(th.URI, "orca://project/dashboard/thread/") {
			t.Fatalf("unexpected thread URI: %s", th.URI)
		}
		// Worktree itself must have zero untracked files (binding lives outside worktree!).
		wtStatus := runCmd(t, th.WorktreePath, "git", "status", "--porcelain")
		if wtStatus != "" {
			t.Fatalf("worktree %s is dirty after ThreadStart:\n%s", th.WorktreePath, wtStatus)
		}
		// Subdirectory lookup resolves the per-thread bundle binding and ThreadCurrent reverse lookup.
		subDir := filepath.Join(th.WorktreePath, "src", "nested")
		if err := os.MkdirAll(subDir, 0755); err != nil {
			t.Fatal(err)
		}
		wantInst, err := binding.CanonicalPath(h.svc.Store.ThreadInstanceBundleFile("dashboard", th.ID))
		if err != nil {
			t.Fatal(err)
		}
		wb, err := binding.Lookup(h.storeRoot, subDir)
		if err != nil || wb == nil || wb.Project != "dashboard" || wb.InstructionsPath != wantInst {
			t.Fatalf("subdirectory binding lookup failed: wb=%+v wantInst=%s err=%v", wb, wantInst, err)
		}
		curRes, err := h.svc.ThreadCurrent(service.CurrentThreadParams{CWD: subDir, IncludeInstructions: true})
		if err != nil || curRes.ThreadURI != th.URI || !strings.Contains(curRes.Instructions, th.URI) {
			t.Fatalf("ThreadCurrent reverse lookup failed: res=%+v err=%v", curRes, err)
		}
	}

	// Verify launched prompts never expose <orca-project-thread> XML headers in chat bubbles.
	for _, row := range h.readLogs(t) {
		rawArgs, _ := row["args"].([]any)
		for idx := 0; idx+1 < len(rawArgs); idx++ {
			if rawArgs[idx] == "--prompt" {
				pText, _ := rawArgs[idx+1].(string)
				if strings.Contains(pText, "<orca-project-thread>") || pText != "テストを実行する" {
					t.Fatalf("expected clean prompt without XML header, got %q", pText)
				}
			}
		}
	}

	// Main clone must have zero tracked modifications or untracked files outside .claude/worktrees.
	mainBranch := runCmd(t, h.targetRepo, "git", "rev-parse", "--abbrev-ref", "HEAD")
	if mainBranch != "main" {
		t.Fatalf("main clone branch changed to %s", mainBranch)
	}
	mainTrackedDiff := runCmd(t, h.targetRepo, "git", "status", "--porcelain", "--untracked-files=no")
	if mainTrackedDiff != "" {
		t.Fatalf("main clone tracked files modified:\n%s", mainTrackedDiff)
	}

	// Update project settings (simulating projects-core2 reflect) and confirm updated instructions file is immediately visible to all bound threads.
	nextFile := filepath.Join(t.TempDir(), "next.md")
	const v2Text = "# 更新指示 v2\n原文: u-ichi/projects-core-config@2222222（AGENTS.md）\n"
	if err := os.WriteFile(nextFile, []byte(v2Text), 0600); err != nil {
		t.Fatal(err)
	}
	updatedProj, err := h.svc.ProjectUpdateSettings(ctx, service.UpdateProjectParams{
		Name:             "dashboard",
		InstructionsFile: nextFile,
		ConfigRepoDir:    h.configRepo,
		SHA:              "2222222",
	})
	if err != nil {
		t.Fatal(err)
	}
	if updatedProj.AppliedSHA != "2222222" {
		t.Fatalf("applied_sha = %q, want 2222222", updatedProj.AppliedSHA)
	}
	gotInst, err := os.ReadFile(botBind.InstructionsPath)
	if err != nil || !strings.Contains(string(gotInst), strings.TrimSpace(v2Text)) || !strings.Contains(string(gotInst), "# Coordinator Rules") {
		t.Fatalf("updated compiled bundle mismatch: %q (err=%v)", string(gotInst), err)
	}
	activeThreads, err := h.svc.ThreadList(ctx, "dashboard", false, false)
	if err != nil || len(activeThreads) != 4 {
		t.Fatalf("expected 4 active threads, got %d err=%v", len(activeThreads), err)
	}
	for _, th := range activeThreads {
		perThreadBytes, rErr := os.ReadFile(h.svc.Store.ThreadInstanceBundleFile("dashboard", th.ID))
		if rErr != nil || !strings.Contains(string(perThreadBytes), strings.TrimSpace(v2Text)) || !strings.Contains(string(perThreadBytes), th.URI) {
			t.Fatalf("expected refreshed per-thread bundle for %s, err=%v", th.ID, rErr)
		}
	}
}

func TestProjectDefaultModelEffortAndAgentDefaults(t *testing.T) {
	h := setupHarness(t)
	ctx := context.Background()

	_, err := h.svc.ProjectCreate(ctx, service.CreateProjectParams{
		Name:                "dashboard",
		Title:               "タスク管理",
		BotName:             "coordinator",
		CoordinatorAgent:    "codex",
		DefaultThreadAgent:  "codex",
		DefaultThreadModel:  "gpt-6.3-astra",
		DefaultThreadEffort: "high",
		AgentDefaults: map[string]store.AgentLaunchDefault{
			"claude": {Model: "claude-opus-5-5", Effort: "medium"},
			"agy":    {Effort: "high"}, // Model omitted -> auto-resolved via DefaultModelForAgent
			"pi":     {Model: "openai-codex/gpt-6-astra", Effort: "medium"},
		},
		DefaultRepo:  "tazuna",
		Instructions: "# 指示\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	thDefault, err := h.svc.ThreadStart(ctx, service.StartThreadParams{
		Project: "dashboard",
		Title:   "既定Codexスレッド",
		Prompt:  "確認する",
	})
	if err != nil {
		t.Fatal(err)
	}
	if thDefault.Agent != "codex" || thDefault.Model != "gpt-6.3-astra" || thDefault.Effort != "high" {
		t.Fatalf("unexpected default codex model/effort: %+v", thDefault)
	}

	thAgy, err := h.svc.ThreadStart(ctx, service.StartThreadParams{
		Project: "dashboard",
		Title:   "Agy標準effort補完",
		Agent:   "agy",
		Prompt:  "確認する",
	})
	if err != nil {
		t.Fatal(err)
	}
	if thAgy.Agent != "antigravity" || thAgy.Model != "gemini-4-neon" || thAgy.Effort != "high" {
		t.Fatalf("expected auto-filled default model gemini-4-neon with effort high, got %+v", thAgy)
	}

	thOverride, err := h.svc.ThreadStart(ctx, service.StartThreadParams{
		Project: "dashboard",
		Title:   "個別モデル上書き",
		Agent:   "claude",
		Model:   "claude-sonnet-5-5",
		Effort:  "low",
		Prompt:  "確認する",
	})
	if err != nil {
		t.Fatal(err)
	}
	if thOverride.Model != "claude-sonnet-5-5" || thOverride.Effort != "low" {
		t.Fatalf("expected explicit override, got %+v", thOverride)
	}
}

func setupCloseProject(t *testing.T) *testHarness {
	t.Helper()
	h := setupHarness(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(h.targetRepo, ".gitignore"), []byte("ignored.txt\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runCmd(t, h.targetRepo, "git", "add", ".gitignore")
	runCmd(t, h.targetRepo, "git", "commit", "-m", "ignore generated file")
	if _, err := h.svc.ProjectCreate(ctx, service.CreateProjectParams{
		Name: "dashboard", BotName: "coordinator", DefaultRepo: "tazuna", Instructions: "# 指示\n",
	}); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestThreadCloseWorktree(t *testing.T) {
	h := setupCloseProject(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name         string
		file         string
		stage        bool
		wantRefusal  bool
		keepWorktree bool
	}{
		{name: "clean"},
		{name: "ignored", file: "ignored.txt"},
		{name: "untracked", file: "draft.txt", wantRefusal: true},
		{name: "unstaged", file: "README.md", wantRefusal: true},
		{name: "staged", file: "README.md", stage: true, wantRefusal: true},
		{name: "keep", file: "README.md", keepWorktree: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th, err := h.svc.ThreadStart(ctx, service.StartThreadParams{
				Project: "dashboard", Title: tc.name, Prompt: "review",
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(th.WorktreePath, tc.file), []byte("draft"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.stage {
				runCmd(t, th.WorktreePath, "git", "add", tc.file)
			}
			p := service.CloseThreadParams{Thread: th.URI, KeepWorktree: tc.keepWorktree}
			closed, err := h.svc.ThreadClose(p)
			if tc.wantRefusal {
				if err == nil || !strings.Contains(err.Error(), tc.file) {
					t.Fatalf("expected refusal listing %s, got %v", tc.file, err)
				}
				current, readErr := h.svc.Store.GetThreadUnlocked(th.Project, th.ID)
				if readErr != nil || current.State != th.State || current.PendingWorktreeRemove {
					t.Fatalf("thread changed after refusal: %+v err=%v", current, readErr)
				}
				p.Force = true
				closed, err = h.svc.ThreadClose(p)
			}
			wantRemoved := !tc.keepWorktree
			if err != nil || closed.State != "closed" || closed.WorktreeRemoved != wantRemoved {
				t.Fatalf("ThreadClose failed: %+v err=%v", closed, err)
			}
		})
	}
}

func TestThreadCloseRefusalPreservesBinding(t *testing.T) {
	h := setupCloseProject(t)
	start := func(t *testing.T) *store.ThreadRecord {
		t.Helper()
		th, err := h.svc.ThreadStart(context.Background(), service.StartThreadParams{
			Project: "dashboard", Title: t.Name(), Prompt: "review",
		})
		if err != nil {
			t.Fatal(err)
		}
		return th
	}
	assertRefusal := func(t *testing.T, th *store.ThreadRecord, want string) {
		t.Helper()
		_, err := h.svc.ThreadClose(service.CloseThreadParams{Thread: th.URI})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("expected refusal containing %q, got %v", want, err)
		}
		current, err := h.svc.Store.GetThreadUnlocked(th.Project, th.ID)
		if err != nil || current.State != th.State || current.ClosedAt != "" || current.PendingWorktreeRemove || current.BindingPath != th.BindingPath {
			t.Errorf("thread changed after refusal: %+v err=%v", current, err)
		}
		b, err := binding.Lookup(h.storeRoot, th.WorktreePath)
		if err != nil || b == nil {
			t.Fatalf("missing binding after refusal: %v", err)
		}
		if _, err := os.Stat(b.InstructionsPath); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("changeDuringRevList", func(t *testing.T) {
		th := start(t)
		bin := t.TempDir()
		git, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("REAL_GIT", git)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
case " $* " in
  *" rev-list "*) grep -q draft README.md || echo draft >> README.md ;;
esac
exec "$REAL_GIT" "$@"
`), 0755); err != nil {
			t.Fatal(err)
		}
		assertRefusal(t, th, "README.md")
	})
	t.Run("ignoredSubmodule", func(t *testing.T) {
		th := start(t)
		wt := th.WorktreePath
		runCmd(t, wt, "git", "-c", "protocol.file.allow=always", "submodule", "add", h.targetRepo, "lib")
		runCmd(t, wt, "git", "config", "-f", ".gitmodules", "submodule.lib.ignore", "dirty")
		runCmd(t, wt, "git", "add", ".gitmodules")
		runCmd(t, wt, "git", "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "add lib")
		runCmd(t, wt, "git", "update-ref", "refs/remotes/origin/main", "HEAD")
		lib := filepath.Join(wt, "lib")
		if err := os.WriteFile(filepath.Join(lib, "README.md"), []byte("draft"), 0644); err != nil {
			t.Fatal(err)
		}
		runCmd(t, lib, "git", "add", "README.md")
		assertRefusal(t, th, "lib")
	})
	t.Run("unreadableDirectory", func(t *testing.T) {
		th := start(t)
		dir := filepath.Join(th.WorktreePath, "notes")
		if err := os.Mkdir(dir, 0000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0700) })
		assertRefusal(t, th, "notes")
	})
}

func TestLifecycleLongTurnWatchAndWakeups(t *testing.T) {
	h := setupHarness(t)
	ctx := context.Background()

	if _, err := h.svc.ProjectCreate(ctx, service.CreateProjectParams{
		Name:               "dashboard",
		Title:              "タスク管理",
		BotName:            "coordinator",
		CoordinatorAgent:   "claude",
		DefaultThreadAgent: "pi",
		DefaultRepo:        "tazuna",
		Instructions:       "# 指示\n",
	}); err != nil {
		t.Fatal(err)
	}

	th, err := h.svc.ThreadStart(ctx, service.StartThreadParams{
		Project: "dashboard",
		Title:   "長時間ビルドと再開予約",
		Prompt:  "フルビルドを回す",
	})
	if err != nil {
		t.Fatal(err)
	}
	if th.State != "working" {
		t.Fatalf("expected working state, got %s", th.State)
	}

	p := service.MessageThreadParams{Project: "dashboard", ToCoordinator: true, Message: "通知"}
	t.Setenv("TEST_MAIL_ERROR", "permission_denied")
	if _, _, err := h.svc.ThreadMessage(ctx, p); err == nil {
		t.Fatal("unexpected fallback")
	}
	t.Setenv("TEST_MAIL_ERROR", "no_active_sender_terminal")
	mail, source, err := h.svc.ThreadMessage(ctx, p)
	if err != nil || source != nil || mail.MessageID != "test_request" {
		t.Fatalf("external send: %+v %v", mail, err)
	}
	t.Setenv("TEST_MAIL_ERROR", "")

	// Rename & checklist & message.
	renamed, err := h.svc.ThreadRename(ctx, service.RenameThreadParams{
		Thread:          th.URI,
		Title:           "長時間ビルドと再開予約",
		StatusPrefix:    "[CI待ち]",
		HasStatusPrefix: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.DisplayTitle != "[CI待ち] 長時間ビルドと再開予約" {
		t.Fatalf("unexpected display title: %q", renamed.DisplayTitle)
	}

	checked, err := h.svc.ThreadChecklist(service.ChecklistThreadParams{
		Thread:  th.URI,
		Goal:    "CI を通して報告する",
		HasGoal: true,
		Checklist: []store.ChecklistItem{
			{ID: "1", Title: "実装とテスト", Status: "done"},
			{ID: "2", Title: "CI 通過確認", Status: "in_progress"},
		},
	})
	if err != nil || len(checked.Checklist) != 2 {
		t.Fatalf("checklist failed: %+v err=%v", checked, err)
	}

	// Advance clock by 750 seconds (> 600s threshold) and transition mock Orca session to "done".
	h.now = h.now.Add(750 * time.Second)
	h.setLiveAgentState(t, th.OrcaSessionID, "done", "全検査が完了し PR を作成しました。")

	if _, err := h.svc.ThreadList(ctx, "dashboard", false, true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_MAIL_ERROR", "permission_denied")
	failed, err := h.svc.RunDaemonTick(ctx, service.TickOptions{})
	if err != nil || len(failed.Events) != 1 || failed.Events[0].NotifiedBot != "" {
		t.Fatalf("failed notification: %+v %v", failed, err)
	}
	t.Setenv("TEST_MAIL_ERROR", "")
	rep, err := h.svc.RunDaemonTick(ctx, service.TickOptions{LongTurnThreshold: 600 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Events) != 1 {
		t.Fatalf("expected 1 watch event, got %+v", rep)
	}
	ev := rep.Events[0]
	if ev.Kind != "thread_turn_completed" || !ev.LongTurn || ev.DurationSec < 750 || ev.NotifiedBot != "coordinator" {
		t.Fatalf("unexpected long-turn event: %+v", ev)
	}

	// Second tick with unchanged state must not send duplicate notifications.
	rep2, err := h.svc.RunDaemonTick(ctx, service.TickOptions{LongTurnThreshold: 600 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep2.Events) != 0 {
		t.Fatalf("expected 0 duplicate events on second tick, got %+v", rep2.Events)
	}

	// Schedule 3 wakeups: 1 coordinator due at +10m, 1 thread due at +10m, 1 cancelled.
	dueAt := h.now.Add(10 * time.Minute).Format(time.RFC3339)
	wCoord, err := h.svc.ScheduleWakeup(service.ScheduleWakeupParams{
		Project:    "dashboard",
		TargetKind: "coordinator",
		WakeAt:     dueAt,
		Subject:    "デプロイ結果確認",
		Message:    "デプロイの状態を確認してください",
	})
	if err != nil {
		t.Fatal(err)
	}
	wThread, err := h.svc.ScheduleWakeup(service.ScheduleWakeupParams{
		Thread:  th.URI,
		WakeAt:  dueAt,
		Subject: "CI 再チェック",
		Message: "CI が完了したか確認してください",
	})
	if err != nil {
		t.Fatal(err)
	}
	wCancel, err := h.svc.ScheduleWakeup(service.ScheduleWakeupParams{
		Project: "dashboard",
		WakeAt:  dueAt,
		Message: "キャンセル対象",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.CancelWakeup(wCancel.ID); err != nil {
		t.Fatal(err)
	}

	// Before dueAt: nothing fires.
	h.now = h.now.Add(5 * time.Minute)
	repEarly, err := h.svc.RunDaemonTick(ctx, service.TickOptions{})
	if err != nil || repEarly.FiredWakeups != 0 {
		t.Fatalf("expected 0 fired before dueAt, got %+v err=%v", repEarly, err)
	}

	// At dueAt: 2 wakeups fire!
	h.now = h.now.Add(5 * time.Minute)
	repDue, err := h.svc.RunDaemonTick(ctx, service.TickOptions{})
	if err != nil || repDue.FiredWakeups != 2 {
		t.Fatalf("expected 2 fired wakeups at dueAt, got %+v err=%v", repDue, err)
	}
	firedList, err := h.svc.ListWakeups("dashboard", "fired")
	if err != nil || len(firedList) != 2 {
		t.Fatalf("expected 2 fired wakeups in ledger, got %+v err=%v", firedList, err)
	}
	_ = wCoord
	_ = wThread

	// Verify thread message and close with unbind.
	mailRes, _, err := h.svc.ThreadMessage(ctx, service.MessageThreadParams{
		Thread:  th.URI,
		Message: "最後の確認をお願いします",
	})
	if err != nil || mailRes.RequestID != "test_request" {
		t.Fatalf("ThreadMessage failed: %+v err=%v", mailRes, err)
	}

	readRes, err := h.svc.ThreadRead(ctx, "", th.URI, 10, true)
	if err != nil || readRes.Read == nil {
		t.Fatalf("ThreadRead failed: %+v err=%v", readRes, err)
	}

	closed, err := h.svc.ThreadClose(service.CloseThreadParams{
		Thread: th.URI,
		Unbind: true,
	})
	if err != nil || closed.State != "closed" {
		t.Fatalf("ThreadClose failed: %+v err=%v", closed, err)
	}
	if wb, _ := binding.Lookup(h.storeRoot, th.WorktreePath); wb != nil {
		t.Fatalf("expected binding to be removed on close --unbind, got %+v", wb)
	}

	// Verify the direct chat payload.
	logs := h.readLogs(t)
	foundFollowup := false
	for _, row := range logs {
		if args, ok := row["args"].([]any); ok && len(args) > 3 && args[0] == "agent" && args[1] == "send" && args[3] == "最後の確認をお願いします" {
			foundFollowup = true
		}
	}
	if !foundFollowup {
		t.Fatalf("expected agent send body in logs, got %d log entries", len(logs))
	}
}

func TestOpenTargetHourlyPrecheckAndBotToolsSync(t *testing.T) {
	h := setupHarness(t)
	ctx := context.Background()

	// Prepare fake binaries for orca-projects, agent-host, and projects-core2.
	tmpBin := t.TempDir()
	fakeOrcaProjects := filepath.Join(tmpBin, "orca-projects")
	if err := os.WriteFile(fakeOrcaProjects, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	fakeAgentHost := filepath.Join(tmpBin, "agent-host")
	if err := os.WriteFile(fakeAgentHost, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	core2StateFile := filepath.Join(tmpBin, "core2-mode.txt")
	if err := os.WriteFile(core2StateFile, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	fakeCore2 := filepath.Join(tmpBin, "projects-core2")
	core2Script := fmt.Sprintf(`#!/bin/sh
mode=$(cat %q)
cmd="$1"
if [ "$cmd" = "instructions-unchanged" ]; then
  if [ "$mode" = "unchanged" ]; then
    echo "変わりなし (1111111)"
    exit 0
  fi
  echo "変更あり"
  exit 1
fi
if [ "$cmd" = "reflect" ]; then
  if [ "$mode" = "fail" ]; then
    echo "git fetch failed" >&2
    exit 1
  fi
  echo "reflected 3333333"
  exit 0
fi
exit 0
`, core2StateFile)
	if err := os.WriteFile(fakeCore2, []byte(core2Script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("U1_ORCA_PROJECTS_BIN", fakeOrcaProjects)
	t.Setenv("U1_AGENT_HOST_BIN", fakeAgentHost)
	t.Setenv("PROJECTS_CORE2_BIN", fakeCore2)

	// Seed existing bot-tools.json with tazuna credential so we verify credentials are preserved while publicar_* and orca-projects are added.
	botOrcaDir := filepath.Join(h.botsDir, "coordinator", ".orca")
	if err := os.MkdirAll(botOrcaDir, 0700); err != nil {
		t.Fatal(err)
	}
	initialTools := `{"servers":[{"name":"tazuna","url":"https://tazuna.u-kt.com/mcp","credential":"keep-secret-token"}]}`
	if err := os.WriteFile(filepath.Join(botOrcaDir, "bot-tools.json"), []byte(initialTools), 0600); err != nil {
		t.Fatal(err)
	}

	// Write projects/dashboard/settings.md ("毎時17分") and projects/dashboard/hourly.md.
	projCfgDir := filepath.Join(h.configRepo, "projects", "dashboard")
	if err := os.MkdirAll(projCfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projCfgDir, "settings.md"), []byte("# タスク管理\n| 毎時の処理 | id | 毎時17分 | Haiku | hourly-run |\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projCfgDir, "hourly.md"), []byte("# タスク管理固有の毎日の処理\n"), 0644); err != nil {
		t.Fatal(err)
	}

	proj, err := h.svc.ProjectCreate(ctx, service.CreateProjectParams{
		Name:             "dashboard",
		Title:            "タスク管理",
		ConfigRepo:       "u-ichi/projects-core-config",
		ConfigProjectDir: "projects/dashboard",
		ConfigRepoDir:    h.configRepo,
		BotName:          "coordinator",
		CoordinatorAgent: "pi",
		DefaultRepo:      "tazuna",
		Instructions:     "# 指示\n",
		SHA:              "1111111",
		EnsureHourly:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if proj.HourlyAutomationID == "" {
		t.Fatalf("expected hourly_automation_id to be populated, got %+v", proj)
	}

	// 1. Verify bot-tools.json preserved tazuna credential and added orca-projects + publicar_u-kt_com + publicar_clinial_co_jp.
	toolsRaw, err := os.ReadFile(filepath.Join(botOrcaDir, "bot-tools.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"keep-secret-token"`, `"orca-projects"`, `"publicar_u-kt_com"`, `"publicar_clinial_co_jp"`} {
		if !strings.Contains(string(toolsRaw), want) {
			t.Fatalf("bot-tools.json missing %s:\n%s", want, string(toolsRaw))
		}
	}

	// 2. Verify EnsureHourlyAutomation idempotency (updates existing automation instead of creating a duplicate) and settings.md minute=17.
	ensRes, err := h.svc.EnsureHourlyAutomation(ctx, service.EnsureHourlyParams{Project: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	if ensRes.Action != "updated" || ensRes.Trigger != "17 * * * *" || !ensRes.LookAroundOff {
		t.Fatalf("unexpected EnsureHourlyAutomation result: %+v", ensRes)
	}

	// 3. Verify HourlyPrecheck behavior across non-05 JST unchanged, non-05 JST changed, 05 JST daily, and reflect failure.
	// h.now is 2026-12-15 00:00 UTC = 09:00 JST (non-05 hour).
	pre1, err := h.svc.HourlyPrecheck(ctx, service.HourlyPrecheckParams{Project: "dashboard", SkipFetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if pre1.ShouldRun || pre1.Reason != "no_action_needed" || pre1.Reflected {
		t.Fatalf("expected skip on unchanged non-05 JST, got %+v", pre1)
	}

	// Changed instructions at 10:17 JST -> reflects in Go and still skips LLM startup!
	if err := os.WriteFile(core2StateFile, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	pre2, err := h.svc.HourlyPrecheck(ctx, service.HourlyPrecheckParams{Project: "dashboard", SkipFetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if pre2.ShouldRun || !pre2.Reflected || pre2.Reason != "no_action_needed" {
		t.Fatalf("expected background reflect without LLM run, got %+v", pre2)
	}

	// Reflect failure -> wakes coordinator automation run (ShouldRun=true, Reason=reflect_error).
	if err := os.WriteFile(core2StateFile, []byte("fail"), 0600); err != nil {
		t.Fatal(err)
	}
	preFail, err := h.svc.HourlyPrecheck(ctx, service.HourlyPrecheckParams{Project: "dashboard", SkipFetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !preFail.ShouldRun || preFail.Reason != "reflect_error" {
		t.Fatalf("expected ShouldRun=true on reflect failure, got %+v", preFail)
	}

	again, err := h.svc.HourlyPrecheck(ctx, service.HourlyPrecheckParams{Project: "dashboard", SkipFetch: true})
	if err != nil || again.ShouldRun {
		t.Fatalf("duplicate failure: %+v %v", again, err)
	}

	// 05:17 JST (2026-12-15 20:17 UTC = 2026-12-16 05:17 JST) -> runs once per day!
	if err := os.WriteFile(core2StateFile, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	h.now = time.Date(2026, 12, 15, 20, 17, 0, 0, time.UTC)
	preDaily1, err := h.svc.HourlyPrecheck(ctx, service.HourlyPrecheckParams{Project: "dashboard", SkipFetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !preDaily1.ShouldRun || preDaily1.Reason != "daily_05_jst" {
		t.Fatalf("expected ShouldRun=true at 05:17 JST, got %+v", preDaily1)
	}
	// Second check in same 05:xx JST day -> skips duplicate daily run.
	preDaily2, err := h.svc.HourlyPrecheck(ctx, service.HourlyPrecheckParams{Project: "dashboard", SkipFetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if preDaily2.ShouldRun {
		t.Fatalf("expected second 05:xx JST check on same day to skip, got %+v", preDaily2)
	}

	// 4. Verify OpenTarget for thread URI (worktree activate) and project URI (bot chats open).
	th, err := h.svc.ThreadStart(ctx, service.StartThreadParams{
		Project: "dashboard",
		Title:   "OpenTarget確認",
		Prompt:  "確認",
	})
	if err != nil {
		t.Fatal(err)
	}
	openTh, err := h.svc.OpenTarget(ctx, service.OpenTargetParams{Target: th.URI})
	if err != nil || openTh.Kind != "thread" || openTh.WorktreePath != th.WorktreePath {
		t.Fatalf("OpenTarget(thread) failed: res=%+v err=%v", openTh, err)
	}
	openCoord, err := h.svc.OpenTarget(ctx, service.OpenTargetParams{Target: "orca://project/dashboard"})
	if err != nil || openCoord.Kind != "coordinator" || openCoord.OrcaSessionID != "chat_home_coord" {
		t.Fatalf("OpenTarget(coordinator) failed: res=%+v err=%v", openCoord, err)
	}
}

func TestProjectEnsureBotAutoCreatesAndSyncsSoulAndTools(t *testing.T) {
	h := setupHarness(t)
	tmp := t.TempDir()
	userData := filepath.Join(tmp, "userdata")
	t.Setenv("ORCA_USER_DATA_PATH", userData)
	// Clear ORCA_BOTS_DIR so ResolveBotsRoot derives <userData>/bots automatically from custom ORCA_USER_DATA_PATH.
	t.Setenv("ORCA_BOTS_DIR", "")
	h.svc.OrcaBotsDir = orcacli.ResolveBotsRoot("")

	// Fake executable binaries so syncBotToolsJSON writes standard MCP servers into .orca/bot-tools.json.
	fakeOrcaProjectsBin := filepath.Join(tmp, "orca-projects")
	fakeAgentHostBin := filepath.Join(tmp, "agent-host")
	for _, bin := range []string{fakeOrcaProjectsBin, fakeAgentHostBin} {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("U1_ORCA_PROJECTS_BIN", fakeOrcaProjectsBin)
	t.Setenv("U1_AGENT_HOST_BIN", fakeAgentHostBin)

	sockDir := filepath.Join(tmp, "sock")
	if err := os.MkdirAll(sockDir, 0755); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "s.sock")
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(sockDir); err != nil {
		t.Fatal(err)
	}
	ln, listenErr := net.Listen("unix", "s.sock")
	_ = os.Chdir(origWD)
	if listenErr != nil {
		t.Fatal(listenErr)
	}
	t.Cleanup(func() { _ = ln.Close() })

	if err := os.MkdirAll(userData, 0755); err != nil {
		t.Fatal(err)
	}
	metaRaw, err := json.Marshal(map[string]any{
		"authToken": "svc-token",
		"transports": []map[string]string{
			{"kind": "unix", "endpoint": sockPath},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userData, "orca-runtime.json"), metaRaw, 0600); err != nil {
		t.Fatal(err)
	}

	var bots []orcacli.BotRecord
	go func() {
		for {
			conn, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			var req struct {
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(line, &req)
			var res any
			switch req.Method {
			case "bots.list":
				res = map[string]any{"bots": bots}
			case "bots.create":
				name, _ := req.Params["name"].(string)
				agent, _ := req.Params["agent"].(string)
				perm, _ := req.Params["permissionMode"].(string)
				botDir := filepath.Join(userData, "bots", name)
				_ = os.MkdirAll(filepath.Join(botDir, ".orca"), 0755)
				_ = os.WriteFile(filepath.Join(botDir, "bot.json"), []byte(`{"id":"bot-product"}`), 0600)
				rec := orcacli.BotRecord{
					ID:             "bot-product",
					Name:           name,
					Folder:         name,
					Agent:          agent,
					PermissionMode: perm,
				}
				bots = append(bots, rec)
				res = map[string]any{"bot": rec}
			}
			_ = json.NewEncoder(conn).Encode(map[string]any{"id": req.ID, "ok": true, "result": res})
			_ = conn.Close()
		}
	}()

	ctx := context.Background()
	proj, err := h.svc.ProjectUpdateSettings(ctx, service.UpdateProjectParams{
		Name:               "product-team",
		Title:              "プロダクトチーム",
		ConfigRepo:         "u-ichi/projects-core-config",
		ConfigProjectDir:   "projects/product-team",
		ConfigRepoDir:      h.configRepo,
		BotName:            "product-team",
		CoordinatorAgent:   "claude",
		DefaultThreadAgent: "claude",
		DefaultRepo:        "projects-core-config",
		Instructions:       "# プロダクト ルール\n原文: u-ichi/projects-core-config@0904429（AGENTS.md）\n",
		SHA:                "0904429",
		EnsureBot:          true,
	})
	if err != nil {
		t.Fatalf("ProjectUpdateSettings(EnsureBot=true) failed: %v", err)
	}
	if proj.BotFolder != "product-team" {
		t.Fatalf("proj.BotFolder = %q, want product-team", proj.BotFolder)
	}

	botDir := filepath.Join(userData, "bots", "product-team")
	soulBytes, err := os.ReadFile(filepath.Join(botDir, "SOUL.md"))
	if err != nil {
		t.Fatalf("expected SOUL.md in auto-created bot folder: %v", err)
	}
	if !strings.Contains(string(soulBytes), "プロダクトチーム") || !strings.Contains(string(soulBytes), "# Coordinator Rules") {
		t.Fatalf("SOUL.md missing compiled coordinator bundle:\n%s", string(soulBytes))
	}

	toolsBytes, err := os.ReadFile(filepath.Join(botDir, ".orca", "bot-tools.json"))
	if err != nil {
		t.Fatalf("expected .orca/bot-tools.json in auto-created bot folder: %v", err)
	}
	for _, wantTool := range []string{`"orca-projects"`, `"publicar_u-kt_com"`, `"publicar_clinial_co_jp"`} {
		if !strings.Contains(string(toolsBytes), wantTool) {
			t.Fatalf("bot-tools.json missing %s:\n%s", wantTool, string(toolsBytes))
		}
	}

	bound, err := binding.Lookup(h.storeRoot, botDir)
	if err != nil || bound == nil || bound.Project != "product-team" {
		t.Fatalf("expected bot folder to be bound to product-team, got bound=%+v err=%v", bound, err)
	}
}
