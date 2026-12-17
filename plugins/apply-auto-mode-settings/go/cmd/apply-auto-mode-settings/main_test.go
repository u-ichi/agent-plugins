package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fakeClaude = `#!/bin/sh
set -eu
echo "$1" >> "$XDG_STATE_HOME/calls"
case "$1" in
  auto-mode)
    [ "$2" = config ] && [ "$CASE" != config-error ] || exit 1
    echo '{"allow":["Run unit tests"],"soft_deny":[],"hard_deny":[],"environment":[]}' ;;
  -p)
    [ "$APPLY_AUTO_MODE_SETTINGS_CHILD" = 1 ]
    cat > "$XDG_STATE_HOME/prompt"
    case "$CASE" in
      timeout) exec sleep 10 ;;
      failure) exit 1 ;;
      invalid) echo '{"result":"invalid"}' ;;
      defer) echo '{"result":"{\"decision\":\"defer\",\"rule\":\"\",\"reason\":\"unclear\"}"}' ;;
      *) echo '{"result":"{\"decision\":\"allow\",\"rule\":\"Run unit tests\",\"reason\":\"requested\"}"}' ;;
    esac ;;
  *) exit 1 ;;
esac
`

func TestPermissionRequest(t *testing.T) {
	for _, tc := range []struct {
		name        string
		skip, allow bool
	}{
		{"default", true, false}, {"child", true, false}, {"local", true, false},
		{"allow", false, true}, {"always", false, true}, {"defer", false, false},
		{"invalid", false, false}, {"failure", false, false}, {"timeout", false, false}, {"config-error", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fake := filepath.Join(dir, "claude")
			if err := os.WriteFile(fake, []byte(fakeClaude), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "conversation.jsonl")
			if err := os.WriteFile(path, []byte(`{"type":"user","message":{"content":"テストを実行してください"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"実行します"}]}}`), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CASE", tc.name)
			t.Setenv("XDG_STATE_HOME", dir)
			t.Setenv(prefix+"CLAUDE", fake)
			t.Setenv(prefix+"TIMEOUT", "1")
			t.Setenv(prefix+"CHILD", "")
			t.Setenv(prefix+"ALWAYS", "")
			t.Setenv("CLAUDE_CODE_REMOTE", "true")
			mode := "auto"
			switch tc.name {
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
				"permission_mode": mode, "transcript_path": path,
				"tool_name": "Bash", "tool_input": map[string]string{"command": "go test ./..."},
			})
			var out bytes.Buffer
			hook(bytes.NewReader(input), &out)
			want := ""
			if tc.allow {
				want = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}` + "\n"
			}
			if out.String() != want {
				t.Fatalf("output %q, want %q", out.String(), want)
			}
			if tc.skip {
				if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
					t.Fatal("unexpected claude call")
				}
				return
			}
			log, err := os.ReadFile(filepath.Join(dir, "apply-auto-mode-settings", "decisions.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			var entry struct{ Decision, Error string }
			if json.Unmarshal(log, &entry) != nil || (entry.Decision == "allow") != tc.allow || (tc.name == "timeout" && !strings.Contains(entry.Error, "deadline")) {
				t.Fatalf("log: %s", log)
			}
			if tc.allow {
				prompt, err := os.ReadFile(filepath.Join(dir, "prompt"))
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range []string{"Run unit tests", "テストを実行してください", "実行します", "Bash", "go test ./..."} {
					if !bytes.Contains(prompt, []byte(s)) {
						t.Errorf("missing %q in %s", s, prompt)
					}
				}
			}
		})
	}
}
