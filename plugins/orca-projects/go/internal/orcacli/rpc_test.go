package orcacli_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/u-ichi/orca-projects/internal/orcacli"
)

type mockOrcaRPCServer struct {
	mu          sync.Mutex
	userDataDir string
	botsRoot    string
	sockPath    string
	listener    net.Listener
	bots        []orcacli.BotRecord
	calls       []string
	lastCreate  map[string]any
	lastUpdate  map[string]any
}

func listenUnixLongPath(t *testing.T, sockPath string) net.Listener {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(sockPath), 0755); err != nil {
		t.Fatal(err)
	}
	if len(sockPath) < 100 {
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Dir(sockPath)); err != nil {
		t.Fatal(err)
	}
	ln, listenErr := net.Listen("unix", filepath.Base(sockPath))
	_ = os.Chdir(wd)
	if listenErr != nil {
		t.Fatal(listenErr)
	}
	return ln
}

func startMockOrcaRPCServer(t *testing.T, userDataDir string, writeRuntimeImmediately bool) *mockOrcaRPCServer {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "s.sock")
	ln := listenUnixLongPath(t, sockPath)
	t.Cleanup(func() { _ = ln.Close() })

	srv := &mockOrcaRPCServer{
		userDataDir: userDataDir,
		botsRoot:    filepath.Join(userDataDir, "bots"),
		sockPath:    sockPath,
		listener:    ln,
	}
	if writeRuntimeImmediately {
		srv.writeRuntimeMetadata(t)
	}

	go srv.serve()
	return srv
}

func (s *mockOrcaRPCServer) writeRuntimeMetadata(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(s.userDataDir, 0755); err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{
		"authToken": "test-secret-token",
		"transports": []map[string]string{
			{"kind": "unix", "endpoint": s.sockPath},
		},
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.userDataDir, "orca-runtime.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func (s *mockOrcaRPCServer) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *mockOrcaRPCServer) handleConn(conn net.Conn) {
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if len(line) == 0 && err != nil {
		return
	}
	var req struct {
		ID        string         `json:"id"`
		AuthToken string         `json:"authToken"`
		Method    string         `json:"method"`
		Params    map[string]any `json:"params"`
	}
	if err := json.Unmarshal(line, &req); err != nil {
		return
	}
	if req.AuthToken != "test-secret-token" {
		_ = json.NewEncoder(conn).Encode(map[string]any{
			"id": req.ID,
			"ok": false,
			"error": map[string]any{
				"code":    "unauthorized",
				"message": "invalid authToken",
			},
		})
		return
	}

	s.mu.Lock()
	s.calls = append(s.calls, req.Method)
	var result any
	var rpcErr map[string]any

	switch req.Method {
	case "bots.list":
		cp := make([]orcacli.BotRecord, len(s.bots))
		copy(cp, s.bots)
		result = map[string]any{"bots": cp}

	case "bots.create":
		s.lastCreate = req.Params
		name, _ := req.Params["name"].(string)
		agent, _ := req.Params["agent"].(string)
		perm, _ := req.Params["permissionMode"].(string)
		folder := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), " ", "-"))
		botDir := filepath.Join(s.botsRoot, folder)
		_ = os.MkdirAll(filepath.Join(botDir, ".orca"), 0755)
		_ = os.WriteFile(filepath.Join(botDir, "bot.json"), []byte(`{"id":"bot-1"}`), 0600)
		created := orcacli.BotRecord{
			ID:             "bot-" + folder,
			Name:           name,
			Folder:         folder,
			Agent:          agent,
			PermissionMode: perm,
		}
		s.bots = append(s.bots, created)
		result = map[string]any{"bot": created}

	case "bots.update":
		s.lastUpdate = req.Params
		botID, _ := req.Params["botId"].(string)
		updates, _ := req.Params["updates"].(map[string]any)
		var updated *orcacli.BotRecord
		for i := range s.bots {
			if s.bots[i].ID == botID {
				if ag, ok := updates["agent"].(string); ok && ag != "" {
					s.bots[i].Agent = ag
				}
				if pm, ok := updates["permissionMode"].(string); ok && pm != "" {
					s.bots[i].PermissionMode = pm
				}
				cp := s.bots[i]
				updated = &cp
				break
			}
		}
		if updated == nil {
			rpcErr = map[string]any{"code": "bot_not_found", "message": "bot not found"}
		} else {
			result = map[string]any{"bot": updated}
		}

	case "bots.chat.open":
		botID, _ := req.Params["botId"].(string)
		result = map[string]any{"sessionId": "home-session-for-" + botID}

	default:
		rpcErr = map[string]any{"code": "method_not_found", "message": "unknown method " + req.Method}
	}
	s.mu.Unlock()

	resp := map[string]any{
		"id": req.ID,
		"ok": rpcErr == nil,
	}
	if rpcErr != nil {
		resp["error"] = rpcErr
	} else {
		resp["result"] = result
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

func TestEnsureBotColdStartCreateUpdateAndHomeChatFallback(t *testing.T) {
	tmp := t.TempDir()
	userData := filepath.Join(tmp, "orca-userdata")
	t.Setenv("ORCA_USER_DATA_PATH", userData)
	t.Setenv("ORCA_BOTS_DIR", "")
	t.Setenv("ORCA_SKIP_OS_OPEN", "1")

	rpcSrv := startMockOrcaRPCServer(t, userData, false)

	cliLog := filepath.Join(tmp, "cli.log")
	mockBin := filepath.Join(tmp, "mock-orca")
	runtimeMetaJSON, err := json.Marshal(map[string]any{
		"authToken": "test-secret-token",
		"transports": []map[string]string{
			{"kind": "unix", "endpoint": rpcSrv.sockPath},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo "$*" >> "` + cliLog + `"
if [ "$1" = "open" ]; then
  mkdir -p "` + userData + `"
  cat <<'EOF' > "` + filepath.Join(userData, "orca-runtime.json") + `"
` + string(runtimeMetaJSON) + `
EOF
  echo '{"ok":true,"result":{}}'
  exit 0
fi
if [ "$1" = "bot" ] && [ "$2" = "set" ]; then
  echo '{"ok":true,"result":{}}'
  exit 0
fi
if [ "$1" = "bot" ] && [ "$2" = "chats" ]; then
  echo '{"ok":true,"result":{"chats":[]}}'
  exit 0
fi
echo '{"ok":true,"result":{}}'
`
	if err := os.WriteFile(mockBin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}

	client := orcacli.NewClient(mockBin)
	client.StartupTimeout = 3 * time.Second
	ctx := context.Background()

	// 1. Cold start: orca-runtime.json is absent initially; EnsureBot calls `orca open`, creates Bot with takingOver=true.
	bot, err := client.EnsureBot(ctx, orcacli.BotEnsureOptions{
		Name:   "product-team",
		Agent:  "claude",
		Model:  "claude-opus-5-5",
		Effort: "medium",
	})
	if err != nil {
		t.Fatalf("EnsureBot create failed: %v", err)
	}
	if !bot.Created || bot.Name != "product-team" || bot.Agent != "claude" || bot.PermissionMode != "full-access" {
		t.Fatalf("unexpected created bot: %+v", bot)
	}
	wantDir := filepath.Join(userData, "bots", "product-team")
	if bot.Dir != wantDir {
		t.Fatalf("bot.Dir = %q, want %q", bot.Dir, wantDir)
	}
	rpcSrv.mu.Lock()
	takingOver, _ := rpcSrv.lastCreate["takingOver"].(bool)
	rpcSrv.mu.Unlock()
	if !takingOver {
		t.Fatalf("expected bots.create to pass takingOver=true, got %+v", rpcSrv.lastCreate)
	}

	// 2. Idempotent update: existing bot with changed agent triggers bots.update, not duplicate bots.create.
	bot2, err := client.EnsureBot(ctx, orcacli.BotEnsureOptions{
		Name:  "product-team",
		Agent: "codex",
	})
	if err != nil {
		t.Fatalf("EnsureBot update failed: %v", err)
	}
	if bot2.Created || bot2.Agent != "codex" {
		t.Fatalf("expected existing bot updated to codex, got %+v", bot2)
	}
	rpcSrv.mu.Lock()
	numBots := len(rpcSrv.bots)
	rpcSrv.mu.Unlock()
	if numBots != 1 {
		t.Fatalf("expected 1 bot in runtime, got %d", numBots)
	}

	// 3. Home Chat fallback: `orca bot chats` returns empty [], so ResolveBotChatSessionID opens Home Chat via RPC `bots.chat.open`.
	sid, err := client.ResolveBotChatSessionID(ctx, "bot:product-team", "")
	if err != nil {
		t.Fatalf("ResolveBotChatSessionID RPC fallback failed: %v", err)
	}
	if sid != "home-session-for-bot-product-team" {
		t.Fatalf("unexpected Home Chat session ID: %q", sid)
	}

	loggedCLI, err := os.ReadFile(cliLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, wantCmd := range []string{
		"open --json",
		"bot set --bot product-team --model claude-opus-5-5 --effort medium --json",
		"bot chats --bot product-team --json",
	} {
		if !strings.Contains(string(loggedCLI), wantCmd) {
			t.Fatalf("expected CLI log to contain %q, got:\n%s", wantCmd, string(loggedCLI))
		}
	}
}
