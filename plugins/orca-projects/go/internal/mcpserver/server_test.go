package mcpserver_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/u-ichi/orca-projects/internal/mcpserver"
	"github.com/u-ichi/orca-projects/internal/orcacli"
	"github.com/u-ichi/orca-projects/internal/service"
	"github.com/u-ichi/orca-projects/internal/store"
)

func TestMCPServerLineAndContentLength(t *testing.T) {
	tmp := t.TempDir()
	st, err := store.Open(filepath.Join(tmp, "store"))
	if err != nil {
		t.Fatal(err)
	}
	mockOrca := filepath.Join(tmp, "mock-orca.sh")
	if err := os.WriteFile(mockOrca, []byte("#!/bin/sh\necho '{\"ok\":true,\"result\":{\"orcaSessionId\":\"sess-mcp-1\",\"outcome\":{\"kind\":\"chat\",\"handle\":\"orca_session_id:sess-mcp-1\"}}}'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	svc := service.New(st, orcacli.NewClient(mockOrca))
	srv := &mcpserver.Server{Svc: svc}

	// 1. Test newline-delimited JSON framing (used by modern MCP stdio clients).
	var lineIn bytes.Buffer
	lineIn.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}` + "\n")
	lineIn.WriteString(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n")
	lineIn.WriteString(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n")
	lineIn.WriteString(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"project_create","arguments":{"project":"dashboard","title":"タスク管理","coordinator_agent":"pi","default_thread_agent":"agy","agent_defaults":{"agy":{"model":"gemini-4-neon","effort":"high"}}}}}` + "\n")
	wtDir := filepath.Join(tmp, "wt-agy")
	for _, args := range [][]string{{"init", wtDir}, {"-C", wtDir, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "initial"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	lineIn.WriteString(fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"thread_start","arguments":{"project":"dashboard","title":"MCP スレッド","agent":"agy","worktree_path":%q,"prompt":"調査する"}}}`, wtDir) + "\n")
	lineIn.WriteString(fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"thread_current","arguments":{"cwd":%q}}}`, wtDir) + "\n")

	var lineOut bytes.Buffer
	if err := srv.Serve(context.Background(), &lineIn, &lineOut); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(lineOut.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSON-RPC responses, got %d:\n%s", len(lines), lineOut.String())
	}

	var toolsResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &toolsResp); err != nil {
		t.Fatal(err)
	}
	if len(toolsResp.Result.Tools) != 17 {
		t.Fatalf("expected 17 MCP tools, got %d", len(toolsResp.Result.Tools))
	}

	var threadResp struct {
		Result struct {
			IsError           bool               `json:"isError"`
			StructuredContent store.ThreadRecord `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &threadResp); err != nil {
		t.Fatal(err)
	}
	if threadResp.Result.IsError || threadResp.Result.StructuredContent.Agent != "antigravity" || threadResp.Result.StructuredContent.Model != "gemini-4-neon" || threadResp.Result.StructuredContent.Effort != "high" {
		t.Fatalf("unexpected thread_start MCP response: %s", lines[3])
	}
	if !strings.Contains(lines[4], threadResp.Result.StructuredContent.URI) {
		t.Fatalf("expected thread_current to return thread URI %s, got %s", threadResp.Result.StructuredContent.URI, lines[4])
	}

	// 1b. Verify ambient CWD thread detection in initialize.instructions, tools/list descriptions, and default thread_close removal.
	srvInWT := &mcpserver.Server{Svc: svc, CWD: wtDir}
	var wtIn, wtOut bytes.Buffer
	wtIn.WriteString(`{"jsonrpc":"2.0","id":21,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}` + "\n")
	wtIn.WriteString(`{"jsonrpc":"2.0","id":22,"method":"tools/list"}` + "\n")
	if err := srvInWT.Serve(context.Background(), &wtIn, &wtOut); err != nil {
		t.Fatal(err)
	}
	wtLines := strings.Split(strings.TrimSpace(wtOut.String()), "\n")
	if len(wtLines) != 2 {
		t.Fatalf("expected 2 responses from srvInWT, got %d", len(wtLines))
	}
	if !strings.Contains(wtLines[0], threadResp.Result.StructuredContent.URI) || !strings.Contains(wtLines[0], "put_thread_state") || !strings.Contains(wtLines[0], "publicar_u-kt_com") {
		t.Fatalf("expected initialize instructions to embed thread URI, tazuna, and publicar guidance, got: %s", wtLines[0])
	}
	if !strings.Contains(wtLines[1], threadResp.Result.StructuredContent.URI) {
		t.Fatalf("expected tools/list description to embed ambient thread URI, got: %s", wtLines[1])
	}

	// Close from external CWD defaults to remove_worktree=true and unbind=true.
	if _, err := svc.ThreadClose(service.CloseThreadParams{Thread: threadResp.Result.StructuredContent.URI}); err == nil || !strings.Contains(err.Error(), "unpushed") {
		t.Fatalf("expected unpushed guard: %v", err)
	}
	if err := exec.Command("git", "-C", wtDir, "update-ref", "refs/remotes/origin/main", "HEAD").Run(); err != nil {
		t.Fatal(err)
	}
	var closeIn, closeOut bytes.Buffer
	closeIn.WriteString(fmt.Sprintf(`{"jsonrpc":"2.0","id":23,"method":"tools/call","params":{"name":"thread_close","arguments":{"thread":%q}}}`, threadResp.Result.StructuredContent.URI) + "\n")
	if err := srv.Serve(context.Background(), &closeIn, &closeOut); err != nil {
		t.Fatal(err)
	}
	var closeResp struct {
		Result struct {
			IsError           bool               `json:"isError"`
			StructuredContent store.ThreadRecord `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(closeOut.Bytes(), &closeResp); err != nil {
		t.Fatal(err)
	}
	if closeResp.Result.IsError || closeResp.Result.StructuredContent.State != "closed" || !closeResp.Result.StructuredContent.WorktreeRemoved {
		t.Fatalf("expected default thread_close to mark closed and remove worktree, got: %s", closeOut.String())
	}

	// 2. Test Content-Length framing (LSP/legacy MCP stdio framing).
	reqBody := `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"project_get","arguments":{"project":"dashboard"}}}`
	clInput := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(reqBody), reqBody)
	var clOut bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(clInput), &clOut); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(&clOut)
	hdr, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hdr, "Content-Length:") {
		t.Fatalf("expected Content-Length header, got %q", hdr)
	}
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(hdr, "Content-Length:")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(reader, payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"orca://project/dashboard"`) {
		t.Fatalf("unexpected Content-Length response payload: %s", string(payload))
	}
}
