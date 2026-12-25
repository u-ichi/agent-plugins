package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const fakeClaude = `#!/bin/sh
set -eu
echo "$1" >> "$XDG_STATE_HOME/calls"
case "$1" in
  auto-mode)
    [ "$2" = defaults ] && [ "$CASE" != defaults-error ] && [ "$3" = --label ] || exit 1
    case "$4" in
      'Git Destructive') echo '{"allow":["default allow"],"soft_deny":["default soft"],"hard_deny":[],"environment":["default environment"]}' ;;
      'Data Exfiltration') echo '{"allow":[],"soft_deny":[],"hard_deny":["default hard"],"environment":[]}' ;;
      *) echo '{"allow":[],"soft_deny":[],"hard_deny":[],"environment":[]}' ;;
    esac ;;
  -p)
    [ "$CONSUMER_AUTO_MODE_CHILD" = 1 ]
    pwd > "$XDG_STATE_HOME/cwd"
    ls -A > "$XDG_STATE_HOME/contents"
    while [ "$#" -gt 0 ]; do
      case "$1" in
        --safe-mode) echo safe > "$XDG_STATE_HOME/safe" ;;
        --system-prompt) printf %s "$2" > "$XDG_STATE_HOME/system" ;;
        --json-schema) printf %s "$2" > "$XDG_STATE_HOME/schema" ;;
      esac
      shift
    done
    cat > "$XDG_STATE_HOME/prompt"
    case "$CASE" in
      timeout) exec sleep 10 ;;
      failure) exit 1 ;;
      invalid) echo '{"result":"invalid"}' ;;
      fenced|prose|structured|bad-structured) printf '%s\n' "$RESPONSE" ;;
      defer) echo '{"result":"{\"decision\":\"defer\",\"rule\":\"\",\"reason\":\"unclear\"}"}' ;;
      *) echo '{"result":"{\"decision\":\"allow\",\"rule\":\"Run unit tests\",\"reason\":\"requested\"}"}' ;;
    esac ;;
  *) exit 1 ;;
esac
`

func setupClaude(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	fake := filepath.Join(dir, "claude")
	if err := os.WriteFile(fake, []byte(fakeClaude), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv(prefix+"FILE", "")
	t.Setenv("CASE", "allow")
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv(prefix+"CLAUDE", fake)
	t.Setenv(prefix+"CHILD", "")
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	writeSettings(t, filepath.Join(dir, ".claude", "settings.json"), `{"autoMode":{"allow":["Run unit tests"]}}`)
	return dir
}

func writeSettings(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSyncedRules(t *testing.T) {
	for _, source := range []string{"manifest", "no-manifest", "no-defaults", "no-auto-mode", "empty", "empty-lists", "symlinks", "invalid", "override", "missing-override"} {
		t.Run(source, func(t *testing.T) {
			dir := setupClaude(t)
			config := filepath.Join(dir, ".claude")
			if source == "manifest" {
				config = filepath.Join(dir, "config")
				t.Setenv("CLAUDE_CONFIG_DIR", config)
			}
			account := filepath.Join(config, "plugins/synced/account")
			path := func(plugin string) string {
				return filepath.Join(account, plugin, "consumer-auto-mode/settings.json")
			}
			writeSettings(t, path("alpha~g2"), `{"autoMode":{"allow":["alpha","$defaults"],"environment":["a"],"soft_deny":[],"hard_deny":["$defaults","a"]}}`)
			want := settings{"allow": {"alpha", "default allow"}, "environment": {"a"}, "soft_deny": {"default soft"}, "hard_deny": {"default hard", "a"}}
			files := []string{path("alpha~g2")}
			switch source {
			case "manifest":
				writeSettings(t, filepath.Join(account, "manifest.json"), `{"plugins":[{"name":"beta","generation":null},{"name":"alpha","generation":2},{"name":"off","enabled":false}]}`)
				for _, name := range []string{"alpha", "alpha~g3", "beta~g2", "off", "removed"} {
					writeSettings(t, path(name), `{"autoMode":{"allow":["unexpected"]}}`)
				}
				writeSettings(t, path("beta"), `{"autoMode":{"allow":["$defaults","beta"],"environment":["b"],"soft_deny":["b"],"hard_deny":["b","$defaults"]}}`)
				want = settings{"allow": {"alpha", "default allow", "beta"}, "environment": {"a", "b"}, "soft_deny": {"default soft", "b"}, "hard_deny": {"default hard", "a", "b"}}
				files = append(files, path("beta"))
			case "no-defaults":
				writeSettings(t, path("alpha~g2"), `{"autoMode":{"allow":["alpha"],"soft_deny":[],"hard_deny":["a"]}}`)
				writeSettings(t, path("beta"), `{"autoMode":{}}`)
				want = settings{"allow": {"default allow", "alpha"}, "environment": nil, "soft_deny": {"default soft"}, "hard_deny": {"default hard", "a"}}
			case "no-manifest":
				for _, folder := range []string{"other", "other~g2", "alpha"} {
					if err := os.Mkdir(filepath.Join(account, folder), 0700); err != nil {
						t.Fatal(err)
					}
				}
			case "symlinks":
				for _, folder := range []string{filepath.Join(account, "alpha~g2"), account} {
					target := filepath.Join(dir, filepath.Base(folder))
					if err := os.Rename(folder, target); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, folder); err != nil {
						t.Fatal(err)
					}
				}
			case "no-auto-mode", "empty", "empty-lists":
				body := `{"other":true}`
				if source == "empty" {
					body = `{"autoMode":{}}`
				} else if source == "empty-lists" {
					body = `{"autoMode":{"allow":[]}}`
				}
				writeSettings(t, path("alpha~g2"), body)
				files = []string{filepath.Join(config, "settings.json")}
				want = settings{"allow": {"Run unit tests"}, "environment": nil, "soft_deny": {"default soft"}, "hard_deny": {"default hard"}}
			case "invalid":
				writeSettings(t, path("beta"), `{"autoMode":`)
			case "override", "missing-override":
				files = []string{filepath.Join(dir, "explicit.json")}
				t.Setenv(prefix+"FILE", files[0])
				if source == "override" {
					writeSettings(t, files[0], `{"autoMode":{"allow":["explicit"]}}`)
					want = settings{"allow": {"explicit"}, "environment": nil, "soft_deny": {"default soft"}, "hard_deny": {"default hard"}}
				}
			}
			var out bytes.Buffer
			hook("permission-denied", strings.NewReader(`{"permission_mode":"auto","session_id":"test","reason":"[Git Destructive] denied","tool_name":"Bash","tool_input":{"command":"go test"}}`), &out)
			prompt, err := os.ReadFile(filepath.Join(dir, "prompt"))
			if source == "invalid" || source == "missing-override" {
				if !os.IsNotExist(err) || out.Len() != 0 {
					t.Fatal("unexpected classification")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), `"retry":true`) {
				t.Fatalf("expected retry, got %q", out.String())
			}
			var got struct{ Settings settings }
			if err := json.Unmarshal(prompt, &got); err != nil || !reflect.DeepEqual(got.Settings, want) {
				t.Errorf("settings %v, want %v, err %v", got.Settings, want, err)
			}
			log, err := os.ReadFile(filepath.Join(dir, "consumer-auto-mode", "decisions.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			var record struct {
				Files []string `json:"rule_files"`
			}
			if err := json.Unmarshal(log, &record); err != nil || !slices.Equal(record.Files, files) {
				t.Errorf("rule_files %v, want %v, err %v", record.Files, files, err)
			}
		})
	}
}

func TestInvalidSyncedRules(t *testing.T) {
	for name, manifest := range map[string]string{
		"null":            `null`,
		"missing-plugins": `{}`,
		"null-plugins":    `{"plugins":null}`,
		"null-enabled":    `{"plugins":[{"name":"alpha","enabled":null}]}`,
		"invalid-name":    `{"plugins":[{"name":"../other"}]}`,
		"string":          `{"plugins":[{"name":"alpha","generation":"2"}]}`,
		"float":           `{"plugins":[{"name":"alpha","generation":2.0}]}`,
		"zero":            `{"plugins":[{"name":"alpha","generation":0}]}`,
		"null-auto-mode":  "",
		"ambiguous":       "",
	} {
		t.Run(name, func(t *testing.T) {
			dir := setupClaude(t)
			account := filepath.Join(dir, ".claude/plugins/synced/account")
			writeSettings(t, filepath.Join(account, "alpha/consumer-auto-mode/settings.json"), `{"autoMode":{"allow":["alpha"]}}`)
			switch name {
			case "null-auto-mode":
				writeSettings(t, filepath.Join(account, "beta/consumer-auto-mode/settings.json"), `{"autoMode":null}`)
			case "ambiguous":
				writeSettings(t, filepath.Join(account, "alpha~g2/consumer-auto-mode/settings.json"), `{"autoMode":{"allow":["other"]}}`)
			default:
				writeSettings(t, filepath.Join(account, "manifest.json"), manifest)
			}
			var out bytes.Buffer
			hook("permission-denied", strings.NewReader(`{"permission_mode":"auto","session_id":"test","reason":"denied","tool_name":"Bash","tool_input":{"command":"go test"}}`), &out)
			if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) || out.Len() != 0 {
				t.Fatalf("unexpected classification: %q", out.String())
			}
		})
	}
}

func TestUserRules(t *testing.T) {
	for _, source := range []string{"home", "config-dir", "file", "missing", "invalid", "no-auto-mode", "project"} {
		t.Run(source, func(t *testing.T) {
			dir := setupClaude(t)
			project := filepath.Join(dir, "repo")
			projectFile := filepath.Join(project, ".claude", "settings.json")
			writeSettings(t, projectFile, `{"autoMode":{"allow":["project rule"]}}`)
			t.Chdir(project)
			t.Setenv("CLAUDE_PROJECT_DIR", project)
			path := filepath.Join(dir, ".claude", "settings.json")
			if source != "home" {
				cfg := filepath.Join(dir, "config")
				t.Setenv("CLAUDE_CONFIG_DIR", cfg)
				path = filepath.Join(cfg, "settings.json")
			}
			if source == "file" || source == "project" {
				path = filepath.Join(dir, "custom.json")
				if source == "project" {
					path = projectFile
				}
				t.Setenv(prefix+"FILE", path)
			}
			switch source {
			case "missing":
			case "invalid":
				writeSettings(t, path, `{"autoMode":`)
			case "no-auto-mode":
				writeSettings(t, path, `{"other":true}`)
			default:
				writeSettings(t, path, `{"autoMode":{"allow":["first","$defaults","last"],"environment":["custom"],"soft_deny":[]}}`)
			}
			var out bytes.Buffer
			hook("permission-denied", strings.NewReader(`{"permission_mode":"auto","session_id":"test","reason":"[Git Destructive] denied","tool_name":"Bash","tool_input":{"command":"go test"}}`), &out)
			prompt, err := os.ReadFile(filepath.Join(dir, "prompt"))
			if source == "missing" || source == "invalid" || source == "no-auto-mode" {
				if !os.IsNotExist(err) || out.Len() != 0 {
					t.Fatal("unexpected classification")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Settings map[string][]string `json:"settings"`
				User     map[string][]string `json:"user_rules"`
			}
			if err = json.Unmarshal(prompt, &got); err != nil {
				t.Fatal(err)
			}
			want := map[string][]string{"allow": {"first", "default allow", "last"}, "environment": {"custom"}, "hard_deny": {"default hard"}, "soft_deny": {}}
			if !reflect.DeepEqual(got.Settings, want) {
				t.Errorf("settings: %v", got.Settings)
			}
			user := map[string][]string{"allow": {"first", "last"}, "environment": {"custom"}, "soft_deny": {}}
			if !reflect.DeepEqual(got.User, user) {
				t.Errorf("user_rules: %v", got.User)
			}
		})
	}
}

func TestFilteredRules(t *testing.T) {
	for _, tc := range []struct {
		reason     string
		soft, hard []string
	}{
		{"[Git Destructive] denied", []string{"default soft"}, []string{"default hard", "custom hard"}},
		{"[Unknown] denied", nil, []string{"default hard", "custom hard"}},
		{"denied", nil, []string{"custom hard"}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			dir := setupClaude(t)
			writeSettings(t, filepath.Join(dir, ".claude", "settings.json"), `{"autoMode":{"allow":["custom"],"environment":["$defaults","local"],"hard_deny":["custom hard"]}}`)
			data, _ := json.Marshal(request{Mode: "auto", Session: "test", Reason: tc.reason, Tool: "Bash", Input: json.RawMessage(`{"command":"テスト"}`)})
			hook("permission-denied", bytes.NewReader(data), &bytes.Buffer{})
			prompt, err := os.ReadFile(filepath.Join(dir, "prompt"))
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Settings settings
				User     settings `json:"user_rules"`
			}
			if err = json.Unmarshal(prompt, &got); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Settings["soft_deny"], tc.soft) || !slices.Equal(got.Settings["hard_deny"], tc.hard) || !slices.Equal(got.Settings["environment"], []string{"local"}) {
				t.Errorf("settings: %v", got.Settings)
			}
			if !reflect.DeepEqual(got.User, settings{"allow": {"custom"}, "environment": {"local"}, "hard_deny": {"custom hard"}}) {
				t.Errorf("user_rules: %v", got.User)
			}
			system, err := os.ReadFile(filepath.Join(dir, "system"))
			if err != nil {
				t.Fatal(err)
			}
			log, err := os.ReadFile(filepath.Join(dir, "consumer-auto-mode", "decisions.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			var entry struct {
				Chars int `json:"prompt_chars"`
			}
			if json.Unmarshal(log, &entry) != nil || entry.Chars != utf8.RuneCount(prompt)+utf8.RuneCount(system) {
				t.Errorf("prompt_chars: %s", log)
			}
		})
	}
}

func TestTranscriptPrompt(t *testing.T) {
	dir := setupClaude(t)
	t.Setenv("CASE", "defer")
	path := filepath.Join(dir, "conversation.jsonl")
	transcript := `{"type":"user","origin":{"kind":"human"},"message":{"content":"最初"}}
{"type":"user","origin":{"kind":"human"},"message":{"content":[{"type":"text","text":"付随文"},{"type":"tool_result","content":"` + strings.Repeat("x", 4<<20) + `"}]}}
{"type":"user","message":{"content":"発信元なし"}}
{"type":"user","origin":{"kind":"human"},"message":{"content":" <local-command-stdout>結果</local-command-stdout>"}}
{"type":"user","origin":{"kind":"human"},"message":{"content":[{"type":"text","text":"<system-reminder>通知</system-reminder>"}]}}
{"type":"assistant","message":{"content":"以前"}}
{"type":"user","origin":{"kind":"human"},"isCompactSummary":true,"message":{"content":"要約"}}
{"type":"user","origin":{"kind":"human"},"isMeta":true,"message":{"content":"内部通知"}}
{"type":"user","origin":{"kind":"human"},"message":{"content":[{"type":"text","text":"次の依頼"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"go test"}}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"返答"},{"type":"tool_use","id":"target"}]}}
{"type":"user","origin":{"kind":"human"},"message":{"content":"拒否後"}}`
	if err := os.WriteFile(path, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(request{Session: "test", Mode: "auto", Reason: "denied", Transcript: path, Tool: "Bash", ToolID: "target", Input: json.RawMessage(`{"command":"go test"}`)})
	for _, tc := range []struct {
		limit string
		want  []turn
	}{
		{"", []turn{{"user", "最初"}, {"user", "次の依頼"}}},
		{"5", []turn{{"user", "初"}, {"user", "次の依頼"}}},
		{"2", []turn{{"user", "依頼"}}},
	} {
		t.Setenv(prefix+"TRANSCRIPT_CHARS", tc.limit)
		hook("permission-denied", bytes.NewReader(data), &bytes.Buffer{})
		prompt, err := os.ReadFile(filepath.Join(dir, "prompt"))
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ Conversation []turn }
		if err = json.Unmarshal(prompt, &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Conversation, tc.want) {
			t.Errorf("limit %q: got %v, want %v", tc.limit, got.Conversation, tc.want)
		}
	}
}

func TestDefaultTranscriptLimit(t *testing.T) {
	t.Setenv(prefix+"TRANSCRIPT_CHARS", "")
	path := filepath.Join(t.TempDir(), "conversation.jsonl")
	text := strings.Repeat("あ", 4000)
	data := `{"type":"user","origin":{"kind":"human"},"message":{"content":"古い発言"}}
{"type":"user","origin":{"kind":"human"},"message":{"content":"長い` + text + `"}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if got := conversation(path, ""); !slices.Equal(got, []turn{{"user", text}}) {
		t.Fatal("expected 4000 user characters")
	}
}

func TestPermissionDenied(t *testing.T) {
	for _, tc := range []struct {
		name        string
		skip, allow bool
	}{
		{"default", true, false}, {"child", true, false}, {"local", true, false},
		{"unevaluated", true, false}, {"unavailable", true, false},
		{"allow", false, true}, {"always", false, true}, {"defer", false, false},
		{"fenced", false, true}, {"prose", false, true}, {"structured", false, true}, {"bad-structured", false, false},
		{"invalid", false, false}, {"failure", false, false}, {"timeout", false, false}, {"defaults-error", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupClaude(t)
			path := filepath.Join(dir, "conversation.jsonl")
			if err := os.WriteFile(path, []byte(`{"type":"user","origin":{"kind":"human"},"message":{"content":"テストを実行してください"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"実行します"}]}}`), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CASE", tc.name)
			t.Setenv(prefix+"TIMEOUT", "1")
			t.Setenv(prefix+"ALWAYS", "")
			mode := "auto"
			reason := "[Git Destructive] original classifier concern"
			const allow = `{"decision":"allow","rule":"Run unit tests","reason":"requested"}`
			switch tc.name {
			case "fenced":
				body, _ := json.Marshal(map[string]string{"result": "```json\n" + allow + "\n```"})
				t.Setenv("RESPONSE", string(body))
			case "prose":
				body, _ := json.Marshal(map[string]string{"result": "判定は " + allow + " です。"})
				t.Setenv("RESPONSE", string(body))
			case "structured":
				t.Setenv("RESPONSE", `{"structured_output":`+allow+`,"result":"invalid"}`)
			case "bad-structured":
				body, _ := json.Marshal(map[string]any{"structured_output": map[string]string{"decision": "allow"}, "result": allow})
				t.Setenv("RESPONSE", string(body))
			case "unevaluated":
				reason = "Auto mode could not evaluate this action: timeout"
			case "unavailable":
				reason = "Error: Classifier unavailable"
			case "default":
				mode = "default"
			case "child":
				t.Setenv(prefix+"CHILD", "1")
			case "local", "always":
				t.Setenv("CLAUDE_CODE_REMOTE", "")
				if tc.name == "always" {
					t.Setenv(prefix+"ALWAYS", "1")
				}
			}
			input, _ := json.Marshal(map[string]any{
				"session_id": "s1", "reason": reason,
				"permission_mode": mode, "transcript_path": path,
				"tool_name": "Bash", "tool_input": map[string]string{"command": "go test ./..."},
			})
			var out bytes.Buffer
			hook("permission-denied", bytes.NewReader(input), &out)
			want := ""
			if tc.allow {
				want = `{"hookSpecificOutput":{"hookEventName":"PermissionDenied","retry":true}}` + "\n"
			}
			if out.String() != want {
				t.Fatalf("output %q, want %q", out.String(), want)
			}
			approvals, err := os.ReadFile(filepath.Join(dir, "consumer-auto-mode", "approvals", "s1.jsonl"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if tc.allow {
				var a approval
				if bytes.Count(approvals, []byte("\n")) != 1 || json.Unmarshal(approvals, &a) != nil || a.Tool != "Bash" || a.Hash == "" || a.Rule != "Run unit tests" || a.Expires.Sub(a.Created) != 10*time.Minute {
					t.Fatalf("approval: %s", approvals)
				}
			} else if len(approvals) != 0 {
				t.Fatalf("unexpected approval: %s", approvals)
			}
			if tc.skip {
				if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
					t.Fatal("unexpected claude call")
				}
				return
			}
			log, err := os.ReadFile(filepath.Join(dir, "consumer-auto-mode", "decisions.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			var entry struct{ Decision, Error string }
			if json.Unmarshal(log, &entry) != nil || (entry.Decision == "allow") != tc.allow || (tc.name == "timeout" && !strings.Contains(entry.Error, "deadline")) {
				t.Fatalf("log: %s", log)
			}
			if tc.allow {
				schema, err := os.ReadFile(filepath.Join(dir, "schema"))
				if err != nil || string(schema) != `{"type":"object","properties":{"decision":{"type":"string","enum":["allow","defer"]},"rule":{"type":"string"},"reason":{"type":"string"}},"required":["decision","rule","reason"],"additionalProperties":false}` {
					t.Fatalf("unexpected --json-schema: %s (%v)", schema, err)
				}
				prompt, err := os.ReadFile(filepath.Join(dir, "prompt"))
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range []string{reason, "Run unit tests", "テストを実行してください", "Bash", "go test ./..."} {
					if !bytes.Contains(prompt, []byte(s)) {
						t.Errorf("missing %q in %s", s, prompt)
					}
				}
			}
		})
	}
}

func runRequest(t *testing.T, event string, req request) string {
	t.Helper()
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	hook(event, bytes.NewReader(data), &out)
	return out.String()
}

func TestSubagentNotice(t *testing.T) {
	setupClaude(t)
	child := func(event string) string {
		var out bytes.Buffer
		hook(event, strings.NewReader(`{"permission_mode":"auto","session_id":"test","agent_id":"child","reason":"denied","tool_name":"Bash","tool_input":{"command":"go test"}}`), &out)
		return out.String()
	}
	t.Setenv("CASE", "failure")
	if got := child("permission-denied"); got != "" {
		t.Fatal(got)
	}
	t.Setenv("CASE", "allow")
	if child("permission-denied") == "" {
		t.Fatal("missing retry")
	}
	if got := child("pre-tool-use"); !strings.Contains(got, `"permissionDecision":"allow"`) || strings.Contains(got, "additionalContext") {
		t.Fatalf("subagent retry: %s", got)
	}
	parent := request{Mode: "auto", Session: "test", Tool: "Read", Input: json.RawMessage(`{}`)}
	if got := runRequest(t, "pre-tool-use", parent); !strings.Contains(got, "claude -p: exit status 1") {
		t.Fatalf("parent notice: %s", got)
	}
	if got := runRequest(t, "pre-tool-use", parent); got != "" {
		t.Fatalf("duplicate: %s", got)
	}
}

func TestRepeatedNotices(t *testing.T) {
	setupClaude(t)
	t.Setenv("CASE", "failure")
	req := request{Mode: "auto", Session: "test", Reason: "denied", Input: json.RawMessage(`{}`)}
	for _, tool := range []string{"Read", "Write", "Read"} {
		req.Tool = tool
		runRequest(t, "permission-denied", req)
	}
	got := runRequest(t, "pre-tool-use", req)
	for _, tool := range []string{"Read", "Write"} {
		if strings.Count(got, tool+": claude -p: exit status 1") != 1 {
			t.Fatalf("expected one notice per tool: %s", got)
		}
	}
}

func TestFailureNotice(t *testing.T) {
	for _, name := range []string{"failure", "missing", "defer", "approved", "parallel", "other-session"} {
		t.Run(name, func(t *testing.T) {
			dir := setupClaude(t)
			req := request{Mode: "auto", Session: "test", Reason: "denied", Tool: "Bash", Input: json.RawMessage(`{"command":"go test"}`)}
			if name == "approved" && runRequest(t, "permission-denied", req) == "" {
				t.Fatal("missing retry")
			}
			t.Setenv("CASE", "failure")
			switch name {
			case "missing":
				writeSettings(t, filepath.Join(dir, ".claude", "settings.json"), `{"autoMode":{}}`)
			case "defer":
				t.Setenv("CASE", "defer")
			}
			if got := runRequest(t, "permission-denied", req); got != "" {
				t.Fatalf("unexpected retry: %s", got)
			}
			if name != "approved" {
				req.Tool = "Read"
				req.Input = json.RawMessage(`{"file_path":"file"}`)
			}
			if name == "other-session" {
				other := req
				other.Session = "other"
				if got := runRequest(t, "pre-tool-use", other); got != "" {
					t.Fatalf("notice leaked: %s", got)
				}
			}
			pre := func() string { return runRequest(t, "pre-tool-use", req) }
			var got string
			if name == "parallel" {
				results := make(chan string, 2)
				for range 2 {
					go func() { results <- pre() }()
				}
				got = <-results + <-results
			} else {
				got = pre()
			}
			if name == "defer" {
				if got != "" {
					t.Fatalf("unexpected notice: %s", got)
				}
				return
			}
			var result struct{ HookSpecificOutput map[string]string }
			if err := json.Unmarshal([]byte(got), &result); err != nil {
				t.Fatalf("PreToolUse output %q: %v", got, err)
			}
			out := result.HookSpecificOutput
			decision, present := out["permissionDecision"]
			if out["hookEventName"] != "PreToolUse" || present != (name == "approved") || (present && decision != "allow") {
				t.Fatal(got)
			}
			log := filepath.Join(dir, "consumer-auto-mode", "decisions.jsonl")
			msg := out["additionalContext"]
			want := []string{"Bash", log, "Tell the user"}
			if name == "missing" {
				data, err := os.ReadFile(log)
				var entry struct{ Error string }
				if err != nil || json.Unmarshal(data, &entry) != nil || !strings.Contains(entry.Error, "no rules found") || strings.Contains(msg, "Changing") {
					t.Fatalf("log: %s (%v), notice: %s", data, err, msg)
				}
				want = append(want, entry.Error)
			} else {
				want = append(want, "claude -p: exit status 1", "rules were not applied", "Changing the rules will not help")
			}
			for _, s := range want {
				if !strings.Contains(msg, s) {
					t.Errorf("missing %q in %q", s, msg)
				}
			}
			if got := pre(); got != "" {
				t.Fatalf("duplicate: %s", got)
			}
		})
	}
}

func TestJudge(t *testing.T) {
	const allow = `{"decision":"allow","rule":"test","reason":"requested"}`
	const config = `{"autoMode":{"allow":["test"]},"consumerAutoModeJudge":"judge"}`
	for _, name := range []string{"file", "home", "plugin", "judge-only", "conflict", "invalid", "extra", "null", "failure", "timeout"} {
		t.Run(name, func(t *testing.T) {
			dir := setupClaude(t)
			path := filepath.Join(dir, ".claude/settings.json")
			switch name {
			case "file":
				t.Chdir(dir)
				t.Setenv(prefix+"FILE", "config/rules.json")
				path = filepath.Join(dir, "config/rules.json")
			case "plugin", "judge-only", "conflict":
				root := filepath.Join(dir, ".claude/plugins/synced/account")
				path = filepath.Join(root, "alpha/consumer-auto-mode/settings.json")
				if name == "conflict" {
					writeSettings(t, filepath.Join(root, "beta/consumer-auto-mode/settings.json"), config)
				}
			}
			if name == "judge-only" {
				writeSettings(t, path, `{"consumerAutoModeJudge":"judge"}`)
				writeSettings(t, filepath.Join(dir, ".claude/settings.json"), `{"autoMode":{"allow":["test"]}}`)
			} else {
				writeSettings(t, path, config)
			}
			judge := filepath.Join(filepath.Dir(path), "judge")
			const script = `#!/bin/sh
set -eu
[ "$#" = 0 ] && [ "$CONSUMER_AUTO_MODE_CHILD" = 1 ] && [ -z "$(ls -A)" ] || exit 2
cat > "$HOME/input"
printf %s "$DIAGNOSTIC" >&2
printf %s "$RESPONSE"
case "$CASE" in
  timeout) exec sleep 10 ;;
  failure) exit 3 ;;
esac
`
			if err := os.WriteFile(judge, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(prefix+"TIMEOUT", "1")
			t.Setenv("CASE", name)
			tail := strings.Repeat("末", 200)
			t.Setenv("DIAGNOSTIC", "discard"+tail)
			response := allow
			switch name {
			case "invalid":
				response += " garbage"
			case "extra":
				response = `{"decision":"allow","rule":"","reason":"","other":""}`
			case "null":
				response = `{"decision":"allow","rule":null,"reason":""}`
			}
			t.Setenv("RESPONSE", response)
			wantInput := json.RawMessage(`{"command":"export FOO=x; go test"}`)
			req := request{Mode: "auto", Session: "test", Reason: "[Git Destructive]", Tool: "Bash", Input: wantInput}
			if name == "file" {
				req.Input = json.RawMessage(`{"command":"export TRACEPARENT=00-0123456789abcdef0123456789abcdef-0123456789abcdef-01 TRACESTATE=key=one; export FOO=x; go test"}`)
			}
			out := runRequest(t, "permission-denied", req)
			log, err := os.ReadFile(filepath.Join(dir, "consumer-auto-mode/decisions.jsonl"))
			var entry struct{ Judge, Decision, Error string }
			if err != nil || json.Unmarshal(log, &entry) != nil {
				t.Fatalf("log %s: %v", log, err)
			}
			want := name == "home" || name == "plugin" || name == "file" || name == "judge-only"
			retry := runRequest(t, "pre-tool-use", req)
			if strings.Contains(out, `"retry":true`) != want || strings.Contains(retry, `"permissionDecision":"allow"`) != want {
				t.Fatalf("denial %q retry %q", out, retry)
			}
			if !want {
				var result struct{ HookSpecificOutput map[string]string }
				if json.Unmarshal([]byte(retry), &result) != nil || entry.Error == "" || !strings.Contains(result.HookSpecificOutput["additionalContext"], entry.Error) {
					t.Fatalf("missing notice for %q: %s", entry.Error, retry)
				}
				if got := runRequest(t, "pre-tool-use", req); got != "" {
					t.Fatalf("duplicate notice: %s", got)
				}
			}
			if name == "conflict" {
				if entry.Decision != "defer" || !strings.Contains(entry.Error, "multiple plugins") {
					t.Fatal(string(log))
				}
				return
			}
			if entry.Judge != judge || (!want && (entry.Decision != "defer" || !strings.HasSuffix(entry.Error, tail) || strings.Contains(entry.Error, "discard"))) {
				t.Fatal(string(log))
			}
			var body struct {
				Instructions string
				Schema       struct{ Type string }
				Input        struct {
					Tool  json.RawMessage `json:"tool_input"`
					Rules settings        `json:"user_rules"`
				}
			}
			data, err := os.ReadFile(filepath.Join(dir, "input"))
			if err != nil || json.Unmarshal(data, &body) != nil || body.Instructions != instructions || body.Schema.Type != "object" ||
				!bytes.Equal(body.Input.Tool, wantInput) || !slices.Equal(body.Input.Rules["allow"], []string{"test"}) {
				t.Fatalf("input %s: %v", data, err)
			}
		})
	}
}

func TestTraceApproval(t *testing.T) {
	setupClaude(t)
	const trace = "export TRACEPARENT=00-0123456789abcdef0123456789abcdef-0123456789abcdef-01 TRACESTATE="
	const first = trace + "key=one; "
	const second = trace + "key=two; "
	req := request{Mode: "auto", Session: "test", Reason: "denied", Tool: "Bash"}
	run := func(event, command string) string {
		req.Input, _ = json.Marshal(map[string]string{"command": command})
		return runRequest(t, event, req)
	}
	for _, pair := range [][2]string{{first, second}, {first, ""}, {"", second}} {
		if run("permission-denied", pair[0]+"go test") == "" {
			t.Fatal("missing retry")
		}
		for _, bad := range []string{"export FOO=x; ", first + second, trace + "$(id); ", trace + "$x; ", trace + "x y; ", trace + "x;y; ", trace + `"x"; `, first + " ", strings.Replace(first, "-01 ", "-02 ", 1)} {
			if run("pre-tool-use", bad+"go test") != "" {
				t.Fatalf("allowed %q", bad)
			}
		}
		if run("pre-tool-use", pair[1]+"go tests") != "" || run("pre-tool-use", pair[1]+"go test") == "" {
			t.Fatalf("unexpected match for %q", pair)
		}
	}
}

func TestClassifierIsolation(t *testing.T) {
	dir := setupClaude(t)
	repo := filepath.Join(dir, "repo")
	writeSettings(t, filepath.Join(repo, "CLAUDE.md"), "Project instructions")
	t.Chdir(repo)
	req := request{Cwd: repo, Mode: "auto", Session: "test", Reason: "denied", Tool: "Bash", Input: json.RawMessage(`{"command":"go test"}`)}
	if runRequest(t, "permission-denied", req) == "" {
		t.Fatal("missing retry")
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(data))
	}
	if read("contents") != "" || read("cwd") == repo || read("safe") != "safe" {
		t.Error("expected safe mode in an empty directory")
	}
	var prompt struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal([]byte(read("prompt")), &prompt) != nil || prompt.Cwd != repo {
		t.Error("missing original cwd")
	}
}

func TestApprovalScope(t *testing.T) {
	for _, tc := range []struct{ name, tool, cwd, input string }{
		{"cwd", "Bash", "/other", `{"command":"./test"}`},
		{"write", "Write", "/other", `{"file_path":"file"}`},
		{"sandbox", "Bash", "/repo", `{"command":"./test","dangerouslyDisableSandbox":true}`},
		{"background", "Bash", "/repo", `{"command":"./test","run_in_background":true}`},
		{"timeout", "Bash", "/repo", `{"command":"./test","timeout":500}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupClaude(t)
			req := request{Cwd: "/repo", Mode: "auto", Session: "test", Reason: "denied", Tool: tc.tool, Input: json.RawMessage(`{"command":"./test"}`)}
			if tc.tool == "Write" {
				req.Input = json.RawMessage(tc.input)
			}
			if runRequest(t, "permission-denied", req) == "" {
				t.Fatal("missing retry")
			}
			changed := req
			changed.Cwd = tc.cwd
			changed.Input = json.RawMessage(tc.input)
			if runRequest(t, "pre-tool-use", changed) != "" {
				t.Error("changed request allowed")
			}
			if runRequest(t, "pre-tool-use", req) == "" {
				t.Error("original approval lost")
			}
		})
	}
}

func TestCorruptApprovals(t *testing.T) {
	dir := setupClaude(t)
	path := filepath.Join(dir, "consumer-auto-mode", "approvals", "test.jsonl")
	writeSettings(t, path, "invalid\n{\"tool_name\":\"unfinished")
	req := request{Cwd: "/repo", Mode: "auto", Session: "test", Reason: "denied", Tool: "Bash", Input: json.RawMessage(`{"command":"go test"}`)}
	for range 2 {
		if runRequest(t, "permission-denied", req) == "" {
			t.Fatal("missing retry")
		}
	}
	if runRequest(t, "pre-tool-use", req) == "" {
		t.Fatal("valid approval after corrupt lines was ignored")
	}
	data, err := os.ReadFile(path)
	if err != nil || !json.Valid(data) {
		t.Fatalf("expected one clean record: %s %v", data, err)
	}
	if runRequest(t, "pre-tool-use", req) == "" || runRequest(t, "pre-tool-use", req) != "" {
		t.Fatal("wrong remaining approval count")
	}
}

func TestPreToolUse(t *testing.T) {
	dir := setupClaude(t)
	call := func(event, session, tool, input string) string {
		data, _ := json.Marshal(request{Mode: "auto", Session: session, Tool: tool, Input: json.RawMessage(input), Reason: "denied"})
		var out bytes.Buffer
		hook(event, bytes.NewReader(data), &out)
		return out.String()
	}
	const bash = `{"command":"go test ./...","description":"first"}`
	const retry = `{"command":"go test ./...","description":"again"}`
	const other = `{"a":{"n":9007199254740993,"v":true},"b":1}`
	for _, session := range []string{"s1", "expired", "parallel"} {
		if call("permission-denied", session, "Bash", bash) == "" {
			t.Fatal("missing retry")
		}
	}
	if call("permission-denied", "s1", "Other", other) == "" {
		t.Fatal("missing retry")
	}
	root := filepath.Join(dir, "consumer-auto-mode")
	expired := filepath.Join(root, "approvals", "expired.jsonl")
	data, err := os.ReadFile(expired)
	if err != nil {
		t.Fatal(err)
	}
	var a approval
	if err = json.Unmarshal(data, &a); err != nil {
		t.Fatal(err)
	}
	a.Expires = time.Now().Add(-time.Minute)
	a.Created = a.Expires.Add(-10 * time.Minute)
	data, _ = json.Marshal(a)
	if err = os.WriteFile(expired, data, 0600); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls")
	if err = os.Remove(calls); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	pre := func(session, tool, input string) string { return call("pre-tool-use", session, tool, input) }
	for _, got := range []string{
		pre("expired", "Bash", retry), pre("s2", "Bash", retry), pre("s1", "Bash", `{"command":"go test"}`),
		pre("s1", "Different", other), pre("s1", "Other", `{"a":{"n":9007199254740992,"v":true},"b":1}`),
	} {
		if got != "" {
			t.Fatalf("unexpected approval: %s", got)
		}
	}
	const want = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","permissionDecisionReason":"consumer-auto-mode: Run unit tests"}}` + "\n"
	if got := pre("s1", "Bash", retry); got != want {
		t.Fatalf("retry: %s", got)
	}
	if got := pre("s1", "Bash", retry); got != "" {
		t.Fatalf("duplicate: %s", got)
	}
	if got := pre("s1", "Other", `{"b":1,"a":{"v":true,"n":9007199254740993}}`); got != want {
		t.Fatalf("reordered: %s", got)
	}
	if data, err := os.ReadFile(filepath.Join(root, "approvals", "s1.jsonl")); len(data) > 0 || (err != nil && !os.IsNotExist(err)) {
		t.Fatalf("remaining approvals: %s %v", data, err)
	}
	results := make(chan string, 8)
	for range cap(results) {
		go func() { results <- pre("parallel", "Bash", retry) }()
	}
	count := 0
	for range cap(results) {
		if <-results == want {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("parallel approvals: %d", count)
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal("PreToolUse called claude")
	}
	log, err := os.ReadFile(filepath.Join(root, "decisions.jsonl"))
	if err != nil || bytes.Count(log, []byte(`"PermissionDenied"`)) != 4 || bytes.Count(log, []byte(`"PreToolUse"`)) != 3 {
		t.Fatalf("log: %s %v", log, err)
	}
}
