package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/u-ichi/orca-projects/internal/service"
	"github.com/u-ichi/orca-projects/internal/store"
)

const ServerVersion = "0.1.0"

type Server struct {
	Svc *service.Service
	CWD string
}

func (s *Server) effectiveCWD() string {
	if strings.TrimSpace(s.CWD) != "" {
		return strings.TrimSpace(s.CWD)
	}
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

func (s *Server) ambientCurrentThread() *service.CurrentThreadResponse {
	if s == nil || s.Svc == nil {
		return nil
	}
	cwd := s.effectiveCWD()
	if cwd == "" {
		return nil
	}
	cur, err := s.Svc.ThreadCurrent(service.CurrentThreadParams{
		CWD:                 cwd,
		IncludeInstructions: true,
	})
	if err != nil || cur == nil {
		return nil
	}
	return cur
}

func buildMCPInstructions(cur *service.CurrentThreadResponse) string {
	if cur != nil && cur.Thread != nil && cur.ThreadURI != "" {
		title := strings.TrimSpace(cur.Thread.DisplayTitle)
		if title == "" {
			title = cur.Thread.ID
		}
		var b strings.Builder
		fmt.Fprintf(&b, "あなたはこの Orca スレッド（thread_uri=%q、title=%q、project=%q）の担当エージェントです。\n", cur.ThreadURI, title, cur.Project)
		fmt.Fprintf(&b, "1. 作業開始時（初回および再開ターンの最初）に、ほかの調査・編集より先に tazuna MCP の put_thread_state（thread_url=%q, title=%q, next=\"claude\"）を呼んで「実行中」に登録してください。\n", cur.ThreadURI, title)
		fmt.Fprintf(&b, "2. 応答を返してターンを終える前に、必ず tazuna MCP の put_thread_state（thread_url=%q, title=%q, next=\"owner\", waiting_for=\"利用者に確認・報告している内容\"）を呼んで「自分の対応」に載せてください（外部完了待ちなら next=\"external\" と check_at）。\n", cur.ThreadURI, title)
		fmt.Fprintf(&b, "3. 利用者から「閉じて」等のクローズ指示を受けたときは、先に tazuna MCP の put_thread_state（thread_url=%q, title=%q, next=\"closed\"）を呼び、最後に orca-projects MCP の thread_close（thread=%q）を呼んで簡潔に完了を返答してください（Orca 上のセッションと作業ツリーが自動で閉じられます）。\n", cur.ThreadURI, title, cur.ThreadURI)
		b.WriteString("4. HTML 資料・一覧・調査結果・設計文書を作成または改訂するときは skill「html-artifact」に従い、標準 MCP の publicar_u-kt_com（プロジェクト指示に publicar.clinial.co.jp の指定があるときは publicar_clinial_co_jp）で公開して URL を返してください。\n")
		b.WriteString("5. 内部 skill 名・playbook 名やファイル読み取りの途中実況はチャット画面に出力せず、結論と必要な根拠だけを簡潔に書いてください。\n")
		if strings.TrimSpace(cur.Instructions) != "" {
			b.WriteString("\n--- 事前結合済みのプロジェクト・スレッド指示 ---\n")
			b.WriteString(strings.TrimSpace(cur.Instructions))
			b.WriteByte('\n')
		}
		return b.String()
	}
	return "Orca プロジェクト管理 MCP です。作業ツリー上で動くスレッドは、開始時に現在の作業ディレクトリで thread_current(cwd=...) を呼んで自分の thread_uri を確認し、tazuna MCP の put_thread_state（開始時 next=\"claude\"、ターン終了前 next=\"owner\" + waiting_for、クローズ時 next=\"closed\" の後に thread_close）を必ず実行してください。コーディネーター Bot は thread_start 直後に同じターンで tazuna MCP の put_thread_state（next=\"claude\"）を呼んで「実行中」へ登録してください。"
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type framingMode int

const (
	framingLine framingMode = iota
	framingContentLength
)

func readFrame(r *bufio.Reader) ([]byte, framingMode, error) {
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && len(strings.TrimSpace(line)) > 0 {
				return []byte(strings.TrimSpace(line)), framingLine, nil
			}
			return nil, framingLine, err
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "content-length:") {
			valStr := strings.TrimSpace(trimmed[len("content-length:"):])
			n, convErr := strconv.Atoi(valStr)
			if convErr != nil || n < 0 || n > 16<<20 {
				return nil, framingContentLength, fmt.Errorf("invalid Content-Length %q", valStr)
			}
			// Consume remaining headers up to blank line.
			for {
				hline, hErr := r.ReadString('\n')
				if hErr != nil {
					return nil, framingContentLength, hErr
				}
				if strings.TrimSpace(hline) == "" {
					break
				}
			}
			buf := make([]byte, n)
			if _, readErr := io.ReadFull(r, buf); readErr != nil {
				return nil, framingContentLength, readErr
			}
			return buf, framingContentLength, nil
		}
		return []byte(trimmed), framingLine, nil
	}
}

func writeFrame(w io.Writer, mode framingMode, resp rpcResponse) error {
	payload, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	if mode == framingContentLength {
		header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
		if _, err := io.WriteString(w, header); err != nil {
			return err
		}
		_, err = w.Write(payload)
		return err
	}
	payload = append(payload, '\n')
	_, err = w.Write(payload)
	return err
}

func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	reader := bufio.NewReader(in)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		raw, mode, err := readFrame(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var req rpcRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			_ = writeFrame(out, mode, rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		// Notifications have no ID and produce no response.
		if len(bytes.TrimSpace(req.ID)) == 0 {
			continue
		}
		resp := s.handleRequest(ctx, req)
		if err := writeFrame(out, mode, resp); err != nil {
			return err
		}
	}
}

func (s *Server) handleRequest(ctx context.Context, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &params)
		proto := params.ProtocolVersion
		if proto == "" {
			proto = "2024-11-05"
		}
		cur := s.ambientCurrentThread()
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "orca-projects",
					"version": ServerVersion,
				},
				"instructions": buildMCPInstructions(cur),
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": toolDefinitions(s.ambientCurrentThread()),
			},
		}
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &call); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			}
		}
		val, toolErr := s.callTool(ctx, call.Name, call.Arguments)
		if toolErr != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]any{
						{"type": "text", "text": toolErr.Error()},
					},
				},
			}
		}
		pretty, _ := json.MarshalIndent(val, "", "  ")
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": string(pretty)},
				},
				"structuredContent": val,
			},
		}
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (any, error) {
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		rawArgs = json.RawMessage("{}")
	}
	switch name {
	case "project_list":
		projects, err := s.Svc.Store.ListProjects()
		if err != nil {
			return nil, err
		}
		return map[string]any{"projects": projects}, nil

	case "project_get":
		var a struct {
			Project string `json:"project"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.Svc.Store.GetProject(a.Project)

	case "project_create":
		var a struct {
			Project             string                              `json:"project"`
			Title               string                              `json:"title"`
			ConfigRepo          string                              `json:"config_repo"`
			ConfigProjectDir    string                              `json:"config_project_dir"`
			ConfigRepoDir       string                              `json:"config_repo_dir"`
			BotName             string                              `json:"bot_name"`
			CoordinatorAgent    string                              `json:"coordinator_agent"`
			DefaultThreadAgent  string                              `json:"default_thread_agent"`
			DefaultThreadModel  string                              `json:"default_thread_model"`
			DefaultThreadEffort string                              `json:"default_thread_effort"`
			AgentDefaults       map[string]store.AgentLaunchDefault `json:"agent_defaults"`
			DefaultRepo         string                              `json:"default_repo"`
			ProjectsRoot        string                              `json:"projects_root"`
			Instructions        string                              `json:"instructions"`
			InstructionsFile    string                              `json:"instructions_file"`
			SkillsSrc           string                              `json:"skills_src"`
			SHA                 string                              `json:"sha"`
			MCPServers          []store.MCPServerSpec               `json:"mcp_servers"`
			RegisterBotTools    bool                                `json:"register_bot_tools"`
			EnsureBot           bool                                `json:"ensure_bot"`
			HourlyMinute        *int                                `json:"hourly_minute"`
			HourlyEnabled       *bool                               `json:"hourly_enabled"`
			EnsureHourly        bool                                `json:"ensure_hourly"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.Svc.ProjectCreate(ctx, service.CreateProjectParams{
			Name:                a.Project,
			Title:               a.Title,
			ConfigRepo:          a.ConfigRepo,
			ConfigProjectDir:    a.ConfigProjectDir,
			ConfigRepoDir:       a.ConfigRepoDir,
			BotName:             a.BotName,
			CoordinatorAgent:    a.CoordinatorAgent,
			DefaultThreadAgent:  a.DefaultThreadAgent,
			DefaultThreadModel:  a.DefaultThreadModel,
			DefaultThreadEffort: a.DefaultThreadEffort,
			AgentDefaults:       a.AgentDefaults,
			DefaultRepo:         a.DefaultRepo,
			ProjectsRoot:        a.ProjectsRoot,
			Instructions:        a.Instructions,
			InstructionsFile:    a.InstructionsFile,
			SkillsSrc:           a.SkillsSrc,
			SHA:                 a.SHA,
			MCPServers:          a.MCPServers,
			RegisterBotTools:    a.RegisterBotTools,
			EnsureBot:           a.EnsureBot,
			HourlyMinute:        a.HourlyMinute,
			HourlyEnabled:       a.HourlyEnabled,
			EnsureHourly:        a.EnsureHourly,
		})

	case "project_update_settings":
		var a struct {
			Project             string                              `json:"project"`
			Title               string                              `json:"title"`
			ConfigRepo          string                              `json:"config_repo"`
			ConfigProjectDir    string                              `json:"config_project_dir"`
			ConfigRepoDir       string                              `json:"config_repo_dir"`
			BotName             string                              `json:"bot_name"`
			CoordinatorAgent    string                              `json:"coordinator_agent"`
			DefaultThreadAgent  string                              `json:"default_thread_agent"`
			DefaultThreadModel  string                              `json:"default_thread_model"`
			DefaultThreadEffort string                              `json:"default_thread_effort"`
			AgentDefaults       map[string]store.AgentLaunchDefault `json:"agent_defaults"`
			DefaultRepo         string                              `json:"default_repo"`
			ProjectsRoot        string                              `json:"projects_root"`
			Instructions        string                              `json:"instructions"`
			InstructionsFile    string                              `json:"instructions_file"`
			SkillsSrc           string                              `json:"skills_src"`
			SHA                 string                              `json:"sha"`
			MCPServers          []store.MCPServerSpec               `json:"mcp_servers"`
			RegisterBotTools    bool                                `json:"register_bot_tools"`
			EnsureBot           bool                                `json:"ensure_bot"`
			HourlyMinute        *int                                `json:"hourly_minute"`
			HourlyEnabled       *bool                               `json:"hourly_enabled"`
			EnsureHourly        bool                                `json:"ensure_hourly"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.Svc.ProjectUpdateSettings(ctx, service.UpdateProjectParams{
			Name:                a.Project,
			Title:               a.Title,
			ConfigRepo:          a.ConfigRepo,
			ConfigProjectDir:    a.ConfigProjectDir,
			ConfigRepoDir:       a.ConfigRepoDir,
			BotName:             a.BotName,
			CoordinatorAgent:    a.CoordinatorAgent,
			DefaultThreadAgent:  a.DefaultThreadAgent,
			DefaultThreadModel:  a.DefaultThreadModel,
			DefaultThreadEffort: a.DefaultThreadEffort,
			AgentDefaults:       a.AgentDefaults,
			DefaultRepo:         a.DefaultRepo,
			ProjectsRoot:        a.ProjectsRoot,
			Instructions:        a.Instructions,
			InstructionsFile:    a.InstructionsFile,
			SkillsSrc:           a.SkillsSrc,
			SHA:                 a.SHA,
			MCPServers:          a.MCPServers,
			RegisterBotTools:    a.RegisterBotTools,
			EnsureBot:           a.EnsureBot,
			HourlyMinute:        a.HourlyMinute,
			HourlyEnabled:       a.HourlyEnabled,
			EnsureHourly:        a.EnsureHourly,
		})

	case "thread_current":
		var a struct {
			CWD                 string `json:"cwd"`
			WorktreePath        string `json:"worktree_path"`
			IncludeInstructions bool   `json:"include_instructions"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		cwd := strings.TrimSpace(a.CWD)
		if cwd == "" {
			cwd = strings.TrimSpace(a.WorktreePath)
		}
		return s.Svc.ThreadCurrent(service.CurrentThreadParams{
			CWD:                 cwd,
			IncludeInstructions: a.IncludeInstructions,
		})

	case "thread_start":
		var a struct {
			Project      string                `json:"project"`
			ThreadID     string                `json:"thread_id"`
			Title        string                `json:"title"`
			StatusPrefix string                `json:"status_prefix"`
			StatusBadge  string                `json:"status_badge"`
			Goal         string                `json:"goal"`
			Agent        string                `json:"agent"`
			Model        string                `json:"model"`
			Effort       string                `json:"effort"`
			Surface      string                `json:"surface"`
			Repo         string                `json:"repo"`
			RepoDir      string                `json:"repo_dir"`
			BaseBranch   string                `json:"base_branch"`
			Branch       string                `json:"branch"`
			WorktreeName string                `json:"worktree_name"`
			WorktreePath string                `json:"worktree_path"`
			Prompt       string                `json:"prompt"`
			Checklist    []store.ChecklistItem `json:"checklist"`
			Focus        bool                  `json:"focus"`
			NoLaunch     bool                  `json:"no_launch"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		repo := a.Repo
		if strings.TrimSpace(repo) == "" {
			repo = a.RepoDir
		}
		prefix := a.StatusPrefix
		if strings.TrimSpace(prefix) == "" {
			prefix = a.StatusBadge
		}
		return s.Svc.ThreadStart(ctx, service.StartThreadParams{
			Project:      a.Project,
			ThreadID:     a.ThreadID,
			Title:        a.Title,
			StatusPrefix: prefix,
			Goal:         a.Goal,
			Agent:        a.Agent,
			Model:        a.Model,
			Effort:       a.Effort,
			Surface:      a.Surface,
			Repo:         repo,
			BaseBranch:   a.BaseBranch,
			Branch:       a.Branch,
			WorktreeName: a.WorktreeName,
			WorktreePath: a.WorktreePath,
			Prompt:       a.Prompt,
			Checklist:    a.Checklist,
			Focus:        a.Focus,
			NoLaunch:     a.NoLaunch,
		})

	case "thread_list":
		var a struct {
			Project       string `json:"project"`
			IncludeClosed bool   `json:"include_closed"`
			RefreshLive   *bool  `json:"refresh_live"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		refresh := true
		if a.RefreshLive != nil {
			refresh = *a.RefreshLive
		}
		threads, err := s.Svc.ThreadList(ctx, a.Project, a.IncludeClosed, refresh)
		if err != nil {
			return nil, err
		}
		return map[string]any{"threads": threads}, nil

	case "thread_read":
		var a struct {
			Project     string `json:"project"`
			Thread      string `json:"thread"`
			ThreadID    string `json:"thread_id"`
			Limit       int    `json:"limit"`
			RefreshLive *bool  `json:"refresh_live"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		th := a.Thread
		if strings.TrimSpace(th) == "" {
			th = a.ThreadID
		}
		refresh := true
		if a.RefreshLive != nil {
			refresh = *a.RefreshLive
		}
		return s.Svc.ThreadRead(ctx, a.Project, th, a.Limit, refresh)

	case "thread_message":
		var a struct {
			Project           string `json:"project"`
			Thread            string `json:"thread"`
			ThreadID          string `json:"thread_id"`
			Sender            string `json:"sender"`
			ToCoordinator     bool   `json:"to_coordinator"`
			NotifyCoordinator bool   `json:"notify_coordinator"`
			Subject           string `json:"subject"`
			Message           string `json:"message"`
			Type              string `json:"type"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		th := a.Thread
		if strings.TrimSpace(th) == "" {
			th = a.ThreadID
		}
		toCoord := a.ToCoordinator || a.NotifyCoordinator || strings.EqualFold(strings.TrimSpace(a.Sender), "thread")
		mailRes, rec, err := s.Svc.ThreadMessage(ctx, service.MessageThreadParams{
			Project:       a.Project,
			Thread:        th,
			Subject:       a.Subject,
			Message:       a.Message,
			Type:          a.Type,
			ToCoordinator: toCoord,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"mail": mailRes, "thread": rec}, nil

	case "thread_rename":
		var a struct {
			Project      string  `json:"project"`
			Thread       string  `json:"thread"`
			ThreadID     string  `json:"thread_id"`
			Title        string  `json:"title"`
			StatusPrefix *string `json:"status_prefix"`
			StatusBadge  *string `json:"status_badge"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		th := a.Thread
		if strings.TrimSpace(th) == "" {
			th = a.ThreadID
		}
		params := service.RenameThreadParams{
			Project: a.Project,
			Thread:  th,
			Title:   a.Title,
		}
		if a.StatusPrefix != nil {
			params.HasStatusPrefix = true
			params.StatusPrefix = *a.StatusPrefix
		} else if a.StatusBadge != nil {
			params.HasStatusPrefix = true
			params.StatusPrefix = *a.StatusBadge
		}
		return s.Svc.ThreadRename(ctx, params)

	case "thread_checklist":
		var a struct {
			Project   string                `json:"project"`
			Thread    string                `json:"thread"`
			ThreadID  string                `json:"thread_id"`
			Goal      *string               `json:"goal"`
			Checklist []store.ChecklistItem `json:"checklist"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		th := a.Thread
		if strings.TrimSpace(th) == "" {
			th = a.ThreadID
		}
		params := service.ChecklistThreadParams{
			Project:   a.Project,
			Thread:    th,
			Checklist: a.Checklist,
		}
		if a.Goal != nil {
			params.HasGoal = true
			params.Goal = *a.Goal
		}
		return s.Svc.ThreadChecklist(params)

	case "thread_close":
		var a struct {
			Project        string `json:"project"`
			Thread         string `json:"thread"`
			ThreadID       string `json:"thread_id"`
			Unbind         *bool  `json:"unbind"`
			RemoveWorktree *bool  `json:"remove_worktree"`
			Force          bool   `json:"force"`
			CWD            string `json:"cwd"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		th := a.Thread
		if strings.TrimSpace(th) == "" {
			th = a.ThreadID
		}
		if strings.TrimSpace(th) == "" {
			if cur := s.ambientCurrentThread(); cur != nil && cur.ThreadURI != "" {
				th = cur.ThreadURI
			}
		}
		keepBinding := a.Unbind != nil && !*a.Unbind
		keepWorktree := a.RemoveWorktree != nil && !*a.RemoveWorktree
		callerCWD := strings.TrimSpace(a.CWD)
		if callerCWD == "" {
			callerCWD = s.effectiveCWD()
		}
		return s.Svc.ThreadClose(service.CloseThreadParams{
			Project:        a.Project,
			Thread:         th,
			Unbind:         !keepBinding,
			KeepBinding:    keepBinding,
			RemoveWorktree: !keepWorktree,
			KeepWorktree:   keepWorktree,
			Force:          a.Force,
			CallerCWD:      callerCWD,
		})

	case "thread_open":
		var a struct {
			Project  string `json:"project"`
			Thread   string `json:"thread"`
			ThreadID string `json:"thread_id"`
			URI      string `json:"uri"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		target := strings.TrimSpace(a.URI)
		if target == "" {
			target = strings.TrimSpace(a.Thread)
		}
		if target == "" {
			target = strings.TrimSpace(a.ThreadID)
		}
		return s.Svc.OpenTarget(ctx, service.OpenTargetParams{
			Project: a.Project,
			Target:  target,
		})

	case "hourly_ensure":
		var a struct {
			Project string `json:"project"`
			Minute  *int   `json:"minute"`
			Enabled *bool  `json:"enabled"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.Svc.EnsureHourlyAutomation(ctx, service.EnsureHourlyParams{
			Project: a.Project,
			Minute:  a.Minute,
			Enabled: a.Enabled,
		})

	case "schedule_wakeup":
		var a struct {
			Project    string `json:"project"`
			TargetKind string `json:"target_kind"`
			TargetType string `json:"target_type"`
			Thread     string `json:"thread"`
			ThreadID   string `json:"thread_id"`
			BotName    string `json:"bot_name"`
			BotChatID  string `json:"bot_chat_id"`
			WakeAt     string `json:"wake_at"`
			Subject    string `json:"subject"`
			Message    string `json:"message"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		tk := a.TargetKind
		if strings.TrimSpace(tk) == "" {
			tk = a.TargetType
		}
		th := a.Thread
		if strings.TrimSpace(th) == "" {
			th = a.ThreadID
		}
		return s.Svc.ScheduleWakeup(service.ScheduleWakeupParams{
			Project:    a.Project,
			TargetKind: tk,
			Thread:     th,
			BotName:    a.BotName,
			BotChatID:  a.BotChatID,
			WakeAt:     a.WakeAt,
			Subject:    a.Subject,
			Message:    a.Message,
		})

	case "list_wakeups":
		var a struct {
			Project string `json:"project"`
			Status  string `json:"status"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		list, err := s.Svc.ListWakeups(a.Project, a.Status)
		if err != nil {
			return nil, err
		}
		return map[string]any{"wakeups": list}, nil

	case "cancel_wakeup":
		var a struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return s.Svc.CancelWakeup(a.ID)

	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}

func objSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func toolDefinitions(cur *service.CurrentThreadResponse) []map[string]any {
	threadCurrentDesc := "現在の作業ディレクトリ（cwd）に紐付く Orca スレッドの thread_uri（orca://project/<project>/thread/<id>）・project・事前結合指示パス（instructions_path）・skills_root を返す。作業ツリー上のスレッドは開始時に cwd を渡して呼び出し、返された thread_uri で tazuna MCP の put_thread_state（開始時 next=\"claude\"、ターン終了前 next=\"owner\" + waiting_for）を必ず更新する。"
	threadCloseDesc := "解決したスレッドを closed にし、既定で作業ツリーの紐付け解除（unbind=true）および Orca セッション・作業ツリーのクローズ削除（remove_worktree=true）を行う。閉じる前に必ず tazuna MCP の put_thread_state（next=\"closed\"）を先に呼ぶこと。"
	if cur != nil && cur.Thread != nil && cur.ThreadURI != "" {
		tTitle := strings.TrimSpace(cur.Thread.DisplayTitle)
		if tTitle == "" {
			tTitle = cur.Thread.ID
		}
		prefix := fmt.Sprintf("【現在のスレッド: thread_uri=%q / title=%q — 作業開始時は tazuna put_thread_state(thread_url=%q, title=%q, next=\"claude\")、ターン終了前は必ず tazuna put_thread_state(thread_url=%q, title=%q, next=\"owner\", waiting_for=\"...\") を呼ぶこと】 ", cur.ThreadURI, tTitle, cur.ThreadURI, tTitle, cur.ThreadURI, tTitle)
		threadCurrentDesc = prefix + threadCurrentDesc
		threadCloseDesc = fmt.Sprintf("【現在のスレッド: %q — クローズ指示時は先に tazuna put_thread_state(thread_url=%q, title=%q, next=\"closed\") を呼び、最後にこの thread_close(thread=%q) を呼ぶこと】 ", cur.ThreadURI, cur.ThreadURI, tTitle, cur.ThreadURI) + threadCloseDesc
	}
	checklistItemSchema := objSchema(map[string]any{
		"id":     strProp("Checklist item ID"),
		"title":  strProp("Step title"),
		"status": strProp("pending | in_progress | done | skipped | failed"),
	}, "title", "status")

	agentDefaultEntrySchema := objSchema(map[string]any{
		"model":  strProp("標準モデル ID（'-' で解除）"),
		"effort": strProp("標準推論レベル（low | medium | high | xhigh | max 等、'-' で解除）"),
	})
	agentDefaultsMapSchema := map[string]any{
		"type":                 "object",
		"description":          "エージェント別の標準 model / effort マップ（キー: claude | codex | antigravity | pi）",
		"additionalProperties": agentDefaultEntrySchema,
	}

	return []map[string]any{
		{
			"name":        "project_list",
			"description": "登録済みの Orca プロジェクト一覧を返す。",
			"inputSchema": objSchema(map[string]any{}),
		},
		{
			"name":        "project_get",
			"description": "指定した Orca プロジェクトの設定（標準エージェント・標準 model/effort・反映済み SHA を含む）を返す。",
			"inputSchema": objSchema(map[string]any{
				"project": strProp("プロジェクト名（例: dashboard）または orca://project/<name>"),
			}, "project"),
		},
		{
			"name":        "project_create",
			"description": "Orca プロジェクトを作成・初期化し、指示と skill ディレクトリを準備して Bot の作業ディレクトリと紐付ける。",
			"inputSchema": objSchema(map[string]any{
				"project":               strProp("プロジェクトのスラッグ（例: dashboard）"),
				"title":                 strProp("表示名（例: タスク管理）"),
				"config_repo":           strProp("設定リポジトリ（例: u-ichi/projects-core-config）"),
				"config_project_dir":    strProp("設定リポジトリ内のディレクトリ（例: projects/dashboard）"),
				"config_repo_dir":       strProp("設定リポジトリのローカル clone パス"),
				"bot_name":              strProp("コーディネーターとして使う Orca Bot 名（例: dashboard）"),
				"coordinator_agent":     strProp("コーディネーターのエージェント（claude | codex | antigravity/agy | pi）"),
				"default_thread_agent":  strProp("スレッドの既定エージェント（claude | codex | antigravity/agy | pi）"),
				"default_thread_model":  strProp("既定スレッドエージェントの標準モデル ID（任意）"),
				"default_thread_effort": strProp("スレッドの標準推論レベル（low | medium | high | xhigh | max 等、任意）"),
				"agent_defaults":        agentDefaultsMapSchema,
				"default_repo":          strProp("スレッドの既定対象リポジトリ名"),
				"instructions":          strProp("初期プロジェクト指示全文"),
				"instructions_file":     strProp("初期プロジェクト指示ファイルのパス"),
				"sha":                   strProp("反映元の commit SHA"),
				"register_bot_tools":    boolProp("mcp_servers を orca bot tools add で登録するか"),
				"ensure_bot":            boolProp("Orca の Unix ソケット JSON-RPC で Bot を無人作成・設定同期するか"),
				"ensure_hourly":         boolProp("毎時の処理の Orca 自動化を登録・更新するか"),
			}, "project"),
		},
		{
			"name":        "project_update_settings",
			"description": "プロジェクト指示・skill・既定エージェント・標準 model/effort・Bot 設定を更新し、Bot と稼働中スレッドの紐付けを最新化する。",
			"inputSchema": objSchema(map[string]any{
				"project":               strProp("プロジェクト名"),
				"title":                 strProp("表示名"),
				"config_repo_dir":       strProp("設定リポジトリのローカル clone パス（skill 同期元）"),
				"bot_name":              strProp("Orca Bot 名"),
				"coordinator_agent":     strProp("claude | codex | antigravity/agy | pi"),
				"default_thread_agent":  strProp("claude | codex | antigravity/agy | pi"),
				"default_thread_model":  strProp("既定スレッドエージェントの標準モデル ID（'-' で解除）"),
				"default_thread_effort": strProp("スレッドの標準推論レベル（'-' で解除）"),
				"agent_defaults":        agentDefaultsMapSchema,
				"default_repo":          strProp("既定対象リポジトリ名"),
				"instructions":          strProp("新しいプロジェクト指示全文"),
				"instructions_file":     strProp("新しいプロジェクト指示ファイルのパス"),
				"sha":                   strProp("反映元の commit SHA"),
				"ensure_bot":            boolProp("Orca の Unix ソケット JSON-RPC で Bot を無人作成・設定同期するか"),
				"ensure_hourly":         boolProp("毎時の処理の Orca 自動化を登録・更新するか"),
			}, "project"),
		},
		{
			"name":        "thread_current",
			"description": threadCurrentDesc,
			"inputSchema": objSchema(map[string]any{
				"cwd":                  strProp("現在の作業ディレクトリの絶対パス"),
				"include_instructions": boolProp("true のとき事前結合済みの指示全文もレスポンスに含める（既定 false）"),
			}, "cwd"),
		},
		{
			"name":        "thread_start",
			"description": "専用の作業ツリーを作成してプロジェクト指示と skill を紐付け、指定エージェント（claude / codex / antigravity(agy) / pi）で Orca スレッドを起動して orca://project/<project>/thread/<id> を発行する。起動直後に同じターンで tazuna MCP の put_thread_state（thread_url=返却された uri, title=display_title, next=\"claude\"）を呼んで「実行中」へ登録すること。",
			"inputSchema": objSchema(map[string]any{
				"project":       strProp("プロジェクト名"),
				"title":         strProp("スレッドの件名"),
				"status_prefix": strProp("件名の先頭に付ける状態表示（任意）"),
				"goal":          strProp("このスレッドで達成するゴール"),
				"agent":         strProp("claude | codex | antigravity (または agy) | pi"),
				"model":         strProp("モデル ID（任意）"),
				"effort":        strProp("推論レベル（任意、model 指定時）"),
				"surface":       strProp("chat | terminal（省略時は Orca 側の既定）"),
				"repo":          strProp("作業対象リポジトリ名（省略時はプロジェクトの default_repo）"),
				"base_branch":   strProp("分岐元ブランチ（省略時は main）"),
				"branch":        strProp("作成する作業ブランチ名（省略時は claude/<slug>）"),
				"worktree_path": strProp("既存の作業ツリーを使う場合の絶対パス（省略時は .claude/worktrees/ に独立作成）"),
				"prompt":        strProp("スレッドに渡す最初の依頼文"),
				"checklist":     map[string]any{"type": "array", "items": checklistItemSchema},
			}, "project", "title"),
		},
		{
			"name":        "thread_list",
			"description": "プロジェクト内のスレッド一覧と最新状態を返す。",
			"inputSchema": objSchema(map[string]any{
				"project":        strProp("プロジェクト名（省略時は全プロジェクト）"),
				"include_closed": boolProp("closed 済みスレッドも含めるか"),
				"refresh_live":   boolProp("Orca から最新の実行状態を照合するか（既定 true）"),
			}),
		},
		{
			"name":        "thread_read",
			"description": "スレッドの台帳情報、現在の実行状態、および直近の会話履歴を読み取る。",
			"inputSchema": objSchema(map[string]any{
				"project":      strProp("プロジェクト名（thread に orca:// URI を渡す場合は省略可）"),
				"thread":       strProp("スレッド ID または orca://project/<project>/thread/<id>"),
				"limit":        map[string]any{"type": "integer", "description": "取得する最新メッセージ件数（1〜100、既定 20）"},
				"refresh_live": boolProp("Orca から最新の履歴を取得するか（既定 true）"),
			}, "thread"),
		},
		{
			"name":        "thread_message",
			"description": "稼働中または待機中のスレッドへ連絡を送るか、to_coordinator=true でスレッドからプロジェクトのコーディネーター Bot へ報告を送る。",
			"inputSchema": objSchema(map[string]any{
				"project":        strProp("プロジェクト名（thread に URI を渡す場合は省略可）"),
				"thread":         strProp("スレッド ID または orca://project/<project>/thread/<id>"),
				"to_coordinator": boolProp("true のとき project 指定だけでもプロジェクトのコーディネーター Bot へ連絡を送る（既定 false はコーディネーターからスレッドへの送信）"),
				"subject":        strProp("件名（省略時はスレッド件名）"),
				"message":        strProp("送る本文"),
				"type":           strProp("handoff | question | dispatch | status（既定 handoff）"),
			}, "message"),
		},
		{
			"name":        "thread_rename",
			"description": "スレッドの件名と状態表示を更新し、Orca の chat タブ名にも同期する。",
			"inputSchema": objSchema(map[string]any{
				"project":       strProp("プロジェクト名（thread に URI を渡す場合は省略可）"),
				"thread":        strProp("スレッド ID または orca://project/<project>/thread/<id>"),
				"title":         strProp("新しい件名（省略時は現在の件名を維持）"),
				"status_prefix": strProp("新しい状態表示（空文字で解除）"),
			}, "thread"),
		},
		{
			"name":        "thread_checklist",
			"description": "スレッドのゴールと進捗チェックリストを更新する。",
			"inputSchema": objSchema(map[string]any{
				"project":   strProp("プロジェクト名（thread に URI を渡す場合は省略可）"),
				"thread":    strProp("スレッド ID または orca://project/<project>/thread/<id>"),
				"goal":      strProp("スレッドのゴール"),
				"checklist": map[string]any{"type": "array", "items": checklistItemSchema},
			}, "thread"),
		},
		{
			"name":        "thread_close",
			"description": threadCloseDesc,
			"inputSchema": objSchema(map[string]any{
				"project":         strProp("プロジェクト名（thread に URI を渡す場合は省略可）"),
				"thread":          strProp("スレッド ID または orca://project/<project>/thread/<id>（現在のスレッド自身から呼ぶ場合は省略可）"),
				"unbind":          boolProp("作業ツリーの紐付けを解除するか（省略時は既定 true）"),
				"remove_worktree": boolProp("Orca 上のセッションと作業ツリーを閉じて削除するか（省略時は既定 true。作業ツリーを残す場合のみ false を指定）"),
				"force":           boolProp("未 push のローカル commit がある場合でも破棄して強制削除するか（既定 false）"),
			}),
		},
		{
			"name":        "thread_open",
			"description": "指定した Orca スレッドの作業ツリー（orca://project/<project>/thread/<id>）またはコーディネーター Bot の Home Chat（orca://project/<project>）を Orca.app 上で開いて前面に表示する。",
			"inputSchema": objSchema(map[string]any{
				"project": strProp("プロジェクト名（uri を渡す場合は省略可）"),
				"thread":  strProp("スレッド ID または orca://project/<project>/thread/<id>"),
				"uri":     strProp("orca://project/<project>/thread/<id> または orca://project/<project>"),
			}),
		},
		{
			"name":        "hourly_ensure",
			"description": "プロジェクトの毎時の処理（skill「hourly-run」相当：非5時台は --precheck で無変更時スキップ・変更時 reflect、JST 5時台は巡回・点検・hourly.md 実行）を Orca の定期自動化（orca automations）に冪等登録し、Bot 組み込みの4時間見回りをオフにする。",
			"inputSchema": objSchema(map[string]any{
				"project": strProp("プロジェクト名（例: dashboard）"),
				"minute":  map[string]any{"type": "integer", "description": "毎時の起動分（0〜59。省略時は settings.md の毎時の処理時刻または 17）"},
				"enabled": boolProp("有効にするか（既定 true、false で無効化）"),
			}, "project"),
		},
		{
			"name":        "schedule_wakeup",
			"description": "指定した RFC3339 時刻にコーディネーター（Bot）またはスレッドへメッセージを送って再開させる予約を登録する（send_later / check_at 相当）。",
			"inputSchema": objSchema(map[string]any{
				"project":     strProp("プロジェクト名"),
				"target_kind": strProp("coordinator | thread（thread 指定時は既定 thread、それ以外は coordinator）"),
				"thread":      strProp("target_kind=thread の対象スレッド ID または URI"),
				"bot_name":    strProp("target_kind=coordinator の宛先 Bot 名（省略時はプロジェクト設定の bot_name）"),
				"bot_chat_id": strProp("特定の Bot チャット ID に送る場合に指定（省略時は Home Chat）"),
				"wake_at":     strProp("発火時刻（RFC3339、例: 2026-12-15T10:00:00+09:00）"),
				"subject":     strProp("メッセージ件名"),
				"message":     strProp("発火時に送る本文"),
			}, "wake_at", "message"),
		},
		{
			"name":        "list_wakeups",
			"description": "登録済みの再開予約一覧を返す。",
			"inputSchema": objSchema(map[string]any{
				"project": strProp("プロジェクト名（省略時は全プロジェクト）"),
				"status":  strProp("pending | fired | cancelled | failed（省略時は全状態）"),
			}),
		},
		{
			"name":        "cancel_wakeup",
			"description": "待機中（pending）の再開予約を取り消す。",
			"inputSchema": objSchema(map[string]any{
				"id": strProp("wakeup ID（wk_...）"),
			}, "id"),
		},
	}
}
