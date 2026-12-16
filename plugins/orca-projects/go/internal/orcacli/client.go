package orcacli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const DefaultMacAppOrcaBin = "/Applications/Orca.app/Contents/Resources/bin/orca"

type LaunchOptions struct {
	Agent        string
	WorktreePath string
	Prompt       string
	Model        string
	Effort       string
	Surface      string // "chat", "terminal", or ""
	Focus        bool
}

type LaunchResult struct {
	OrcaSessionID string          `json:"orca_session_id,omitempty"`
	Handle        string          `json:"handle,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	Raw           json.RawMessage `json:"raw,omitempty"`
}

type LiveAgent struct {
	OrcaSessionID        string `json:"orcaSessionId"`
	Kind                 string `json:"kind"`
	Agent                string `json:"agent"`
	State                string `json:"state"`
	WorktreeID           string `json:"worktreeId"`
	Workspace            string `json:"workspace"`
	Repo                 string `json:"repo"`
	Title                string `json:"title"`
	LastAssistantMessage string `json:"lastAssistantMessage"`
	UpdatedAt            int64  `json:"updatedAt"`
}

type ReadResult struct {
	State   string          `json:"state,omitempty"`
	Entries json.RawMessage `json:"entries,omitempty"`
	Text    string          `json:"text,omitempty"`
	Raw     json.RawMessage `json:"raw,omitempty"`
}

type MailOptions struct {
	To      string // e.g. "bot:coordinator", "orca_session_id:<id>", "dispatch:<id>", "term_..."
	Chat    string // optional chat ID or "new" for bot targets
	Subject string
	Body    string
	Type    string // "status", "dispatch", "handoff", "question"
}

type MailResult struct {
	RequestID string          `json:"request_id,omitempty"`
	MessageID string          `json:"message_id,omitempty"`
	Raw       json.RawMessage `json:"raw,omitempty"`
}

type WorktreeCreateOptions struct {
	RepoPath   string
	Name       string
	Branch     string
	BaseBranch string
}

type WorktreeInfo struct {
	ID     string
	Path   string
	Branch string
}

type Client struct {
	Bin            string
	Environment    string
	TempDir        string
	StartupTimeout time.Duration
}

func ResolveBinary() (string, error) {
	if env := strings.TrimSpace(os.Getenv("ORCA_BIN")); env != "" {
		return env, nil
	}
	if st, err := os.Stat(DefaultMacAppOrcaBin); err == nil && !st.IsDir() && st.Mode()&0111 != 0 {
		return DefaultMacAppOrcaBin, nil
	}
	if p, err := exec.LookPath("orca"); err == nil {
		return p, nil
	}
	return "", errors.New("orca CLI binary not found (set ORCA_BIN or install Orca.app)")
}

func NewClient(bin string) *Client {
	return &Client{
		Bin:         strings.TrimSpace(bin),
		Environment: strings.TrimSpace(os.Getenv("ORCA_PROJECTS_ENVIRONMENT")),
	}
}

func StripSessionPrefix(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "orca_session_id:")
}

func FormatSessionTarget(id string) string {
	clean := StripSessionPrefix(id)
	if clean == "" {
		return ""
	}
	return "orca_session_id:" + clean
}

func (c *Client) resolveBin() (string, error) {
	if c.Bin != "" {
		return c.Bin, nil
	}
	return ResolveBinary()
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, error) {
	bin, err := c.resolveBin()
	if err != nil {
		return nil, err
	}
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, args...)
	if c.Environment != "" && !hasFlag(args, "--environment") {
		fullArgs = append(fullArgs, "--environment", c.Environment)
	}
	cmd := exec.CommandContext(ctx, bin, fullArgs...)
	if bin == DefaultMacAppOrcaBin && os.Getenv("ORCA_USER_DATA_PATH") == "" {
		if home, err := os.UserHomeDir(); err == nil {
			guiDataDir := filepath.Join(home, "Library", "Application Support", "orca")
			if info, err := os.Stat(guiDataDir); err != nil || !info.IsDir() {
				dir := filepath.Join(home, "orca-home", "userdata")
				if info, err := os.Stat(dir); err == nil && info.IsDir() {
					cmd.Env = append(os.Environ(), "ORCA_USER_DATA_PATH="+dir)
				}
			}
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = strings.TrimSpace(stdout.String())
		}
		if errText != "" {
			if stdout.Len() == 0 {
				return stderr.Bytes(), fmt.Errorf("orca %s: %w (%s)", args[0], err, errText)
			}
			return stdout.Bytes(), fmt.Errorf("orca %s: %w (%s)", args[0], err, errText)
		}
		return stdout.Bytes(), fmt.Errorf("orca %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name || strings.HasPrefix(a, name+"=") {
			return true
		}
	}
	return false
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func subMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	sub, _ := m[key].(map[string]any)
	return sub
}

func unwrapEnvelope(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	var env map[string]any
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, err
	}
	if okVal, hasOK := env["ok"].(bool); hasOK && !okVal {
		if errObj := subMap(env, "error"); errObj != nil {
			if msg := firstString(errObj, "message", "detail", "code"); msg != "" {
				return env, errors.New(msg)
			}
		}
		return env, errors.New("orca command returned ok=false")
	}
	if res := subMap(env, "result"); res != nil {
		return res, nil
	}
	return env, nil
}

func (c *Client) AgentLaunch(ctx context.Context, opts LaunchOptions) (LaunchResult, error) {
	args := []string{"agent", "launch", "--agent", opts.Agent}
	if strings.TrimSpace(opts.WorktreePath) != "" {
		wt := strings.TrimSpace(opts.WorktreePath)
		if !strings.Contains(wt, ":") || strings.HasPrefix(wt, "/") {
			wt = "path:" + wt
		}
		args = append(args, "--worktree", wt)
	}
	if strings.TrimSpace(opts.Prompt) != "" {
		args = append(args, "--prompt", opts.Prompt)
	}
	if strings.TrimSpace(opts.Model) != "" {
		args = append(args, "--model", strings.TrimSpace(opts.Model))
		if strings.TrimSpace(opts.Effort) != "" {
			args = append(args, "--effort", strings.TrimSpace(opts.Effort))
		}
	}
	if strings.TrimSpace(opts.Surface) != "" {
		args = append(args, "--surface", strings.TrimSpace(opts.Surface))
	}
	if opts.Focus {
		args = append(args, "--focus")
	}
	args = append(args, "--json")

	out, err := c.run(ctx, args...)
	if err != nil {
		return LaunchResult{}, err
	}
	res, parseErr := unwrapEnvelope(out)
	if parseErr != nil {
		return LaunchResult{Raw: append(json.RawMessage(nil), bytes.TrimSpace(out)...)}, parseErr
	}
	outcome := subMap(res, "outcome")
	if outcome == nil {
		if launch := subMap(res, "launch"); launch != nil {
			outcome = subMap(launch, "outcome")
		}
	}
	sessionID := firstString(res, "orcaSessionId", "sessionId", "chatSessionId")
	if sessionID == "" && outcome != nil {
		sessionID = firstString(outcome, "orcaSessionId", "sessionId", "chatSessionId", "id")
	}
	handle := firstString(res, "handle", "agentTerminalHandle")
	kind := firstString(res, "kind")
	if outcome != nil {
		if handle == "" {
			handle = firstString(outcome, "handle", "terminalHandle")
		}
		if kind == "" {
			kind = firstString(outcome, "kind")
		}
	}
	if sessionID == "" && strings.HasPrefix(handle, "orca_session_id:") {
		sessionID = StripSessionPrefix(handle)
	}
	if sessionID == "" && kind == "chat" && handle != "" && !strings.HasPrefix(handle, "term_") {
		sessionID = StripSessionPrefix(handle)
	}
	return LaunchResult{
		OrcaSessionID: StripSessionPrefix(sessionID),
		Handle:        handle,
		Kind:          kind,
		Raw:           append(json.RawMessage(nil), bytes.TrimSpace(out)...),
	}, nil
}

func (c *Client) WorktreeCreate(ctx context.Context, opts WorktreeCreateOptions) (WorktreeInfo, error) {
	repo := strings.TrimSpace(opts.RepoPath)
	if repo == "" {
		return WorktreeInfo{}, errors.New("empty repo path for worktree create")
	}
	if !strings.Contains(repo, ":") || strings.HasPrefix(repo, "/") {
		repo = "path:" + repo
	}
	args := []string{"worktree", "create", "--repo", repo, "--name", strings.TrimSpace(opts.Name), "--setup", "skip", "--no-parent"}
	if strings.TrimSpace(opts.Branch) != "" {
		args = append(args, "--branch", strings.TrimSpace(opts.Branch))
	}
	if strings.TrimSpace(opts.BaseBranch) != "" {
		args = append(args, "--base-branch", strings.TrimSpace(opts.BaseBranch))
	}
	args = append(args, "--json")
	out, err := c.run(ctx, args...)
	if err != nil {
		return WorktreeInfo{}, err
	}
	res, err := unwrapEnvelope(out)
	if err != nil {
		return WorktreeInfo{}, err
	}
	wtMap := subMap(res, "worktree")
	if wtMap == nil {
		wtMap = res
	}
	wtPath := firstString(wtMap, "path")
	if wtPath == "" {
		if gitMap := subMap(wtMap, "git"); gitMap != nil {
			wtPath = firstString(gitMap, "path")
		}
	}
	if wtPath == "" {
		return WorktreeInfo{}, errors.New("orca worktree create returned no path")
	}
	branch := strings.TrimPrefix(firstString(wtMap, "branch"), "refs/heads/")
	return WorktreeInfo{
		ID:     firstString(wtMap, "id", "worktreeId"),
		Path:   wtPath,
		Branch: branch,
	}, nil
}

func (c *Client) WorktreeSet(ctx context.Context, worktreePath, displayName, workspaceStatus string) error {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return errors.New("empty worktree path")
	}
	if !strings.Contains(wt, ":") || strings.HasPrefix(wt, "/") {
		wt = "path:" + wt
	}
	args := []string{"worktree", "set", "--worktree", wt}
	changed := false
	if strings.TrimSpace(displayName) != "" {
		args = append(args, "--display-name", strings.TrimSpace(displayName))
		changed = true
	}
	if strings.TrimSpace(workspaceStatus) != "" {
		args = append(args, "--workspace-status", strings.TrimSpace(workspaceStatus))
		changed = true
	}
	if !changed {
		return nil
	}
	args = append(args, "--json")
	out, err := c.run(ctx, args...)
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

func (c *Client) WorktreeRemove(ctx context.Context, worktreePath string, force, deleteBranch bool) error {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return errors.New("empty worktree path")
	}
	if !strings.Contains(wt, ":") || strings.HasPrefix(wt, "/") {
		wt = "path:" + wt
	}
	args := []string{"worktree", "rm", "--worktree", wt}
	if force {
		args = append(args, "--force")
	}
	if deleteBranch {
		args = append(args, "--delete-branch")
	}
	args = append(args, "--json")
	out, err := c.run(ctx, args...)
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

func (c *Client) AgentSend(ctx context.Context, sessionID, text string) (MailResult, error) {
	target := FormatSessionTarget(sessionID)
	if target == "" {
		return MailResult{}, errors.New("empty session ID for agent send")
	}
	out, err := c.run(ctx, "agent", "send", target, text, "--json")
	if err != nil {
		return MailResult{}, err
	}
	res, parseErr := unwrapEnvelope(out)
	if parseErr != nil {
		return MailResult{Raw: append(json.RawMessage(nil), bytes.TrimSpace(out)...)}, parseErr
	}
	if len(res) == 0 {
		return MailResult{}, errors.New("orca agent send returned empty result")
	}
	requestID := firstString(res, "request_id", "requestId")
	if requestID == "" {
		requestID = firstString(subMap(res, "receipt"), "request_id", "requestId")
	}
	msgID := firstString(res, "messageId", "id", "message_id")
	if msgID == "" {
		msgID = firstString(subMap(res, "receipt"), "messageId", "id", "message_id")
		if msgID == "" {
			msgID = requestID
		}
	}
	return MailResult{RequestID: requestID, MessageID: msgID,
		Raw: append(json.RawMessage(nil), bytes.TrimSpace(out)...),
	}, nil
}

func (c *Client) ResolveBotChatSessionID(ctx context.Context, botName, preferredChatID string) (string, error) {
	bot := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(botName), "bot:"))
	if bot == "" {
		return "", errors.New("empty bot name")
	}
	if pref := strings.TrimSpace(preferredChatID); pref != "" && pref != "new" {
		return StripSessionPrefix(pref), nil
	}
	out, err := c.run(ctx, "bot", "chats", "--bot", bot, "--json")
	if err == nil {
		if res, uErr := unwrapEnvelope(out); uErr == nil {
			if chats, ok := res["chats"].([]any); ok && len(chats) > 0 {
				for _, item := range chats {
					m, ok := item.(map[string]any)
					if !ok || m == nil {
						continue
					}
					if closed, _ := m["closed"].(bool); closed {
						continue
					}
					cid := firstString(m, "id", "orcaSessionId", "sessionId")
					if cid == "" {
						continue
					}
					if home, _ := m["home"].(bool); home {
						return StripSessionPrefix(cid), nil
					}
				}
				if sid, openErr := c.OpenBotHomeChatRPC(ctx, bot); openErr == nil && sid != "" {
					return sid, nil
				}
				return "", fmt.Errorf("bot %q has no open Home Chat", bot)
			}
			if sid, openErr := c.OpenBotHomeChatRPC(ctx, bot); openErr == nil && sid != "" {
				return sid, nil
			}
			return "", fmt.Errorf("bot %q has no active chats", bot)
		} else {
			err = uErr
		}
	}
	if sid, openErr := c.OpenBotHomeChatRPC(ctx, bot); openErr == nil && sid != "" {
		return sid, nil
	}
	return "", err
}

func (c *Client) TerminalRename(ctx context.Context, termHandle, title string) error {
	h := strings.TrimSpace(termHandle)
	if !strings.HasPrefix(h, "term_") {
		return errors.New("not a terminal handle")
	}
	out, err := c.run(ctx, "terminal", "rename", "--terminal", h, "--title", title, "--json")
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

func (c *Client) ChatRename(ctx context.Context, sessionID, name string) error {
	cleanID := StripSessionPrefix(sessionID)
	if cleanID == "" {
		return errors.New("empty session ID for chat rename")
	}
	out, err := c.run(ctx, "chat", "rename", "--session", cleanID, "--name", name, "--json")
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

func (c *Client) AgentList(ctx context.Context, worktreeSelector, stateFilter string) ([]LiveAgent, error) {
	args := []string{"agent", "list"}
	if strings.TrimSpace(worktreeSelector) != "" {
		args = append(args, "--worktree", strings.TrimSpace(worktreeSelector))
	}
	if strings.TrimSpace(stateFilter) != "" {
		args = append(args, "--state", strings.TrimSpace(stateFilter))
	}
	args = append(args, "--json")
	out, err := c.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	res, err := unwrapEnvelope(out)
	if err != nil {
		return nil, err
	}
	rawList, err := json.Marshal(res["agents"])
	if err != nil || string(rawList) == "null" {
		return nil, nil
	}
	var agents []LiveAgent
	if err := json.Unmarshal(rawList, &agents); err != nil {
		return nil, err
	}
	for i := range agents {
		agents[i].OrcaSessionID = StripSessionPrefix(agents[i].OrcaSessionID)
	}
	return agents, nil
}

func (c *Client) AgentShow(ctx context.Context, sessionID string) (*LiveAgent, error) {
	target := FormatSessionTarget(sessionID)
	if target == "" {
		return nil, errors.New("empty session ID")
	}
	out, err := c.run(ctx, "agent", "show", target, "--json")
	if err != nil {
		return nil, err
	}
	res, err := unwrapEnvelope(out)
	if err != nil {
		return nil, err
	}
	// Support top-level agent fields, nested "agent" object, or "places" array from Orca 1.4+.
	targetMap := res
	if sub := subMap(res, "agent"); sub != nil {
		targetMap = sub
	} else if places, ok := res["places"].([]any); ok && len(places) > 0 {
		if firstPlace, ok := places[0].(map[string]any); ok && firstPlace != nil {
			targetMap = firstPlace
		}
	}
	rawBytes, err := json.Marshal(targetMap)
	if err != nil {
		return nil, err
	}
	var a LiveAgent
	if err := json.Unmarshal(rawBytes, &a); err != nil {
		return nil, err
	}
	if a.OrcaSessionID == "" {
		a.OrcaSessionID = StripSessionPrefix(sessionID)
	} else {
		a.OrcaSessionID = StripSessionPrefix(a.OrcaSessionID)
	}
	return &a, nil
}

func (c *Client) AgentRead(ctx context.Context, sessionID string, limit int) (ReadResult, error) {
	target := FormatSessionTarget(sessionID)
	if target == "" {
		return ReadResult{}, errors.New("empty session ID")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	out, err := c.run(ctx, "agent", "read", target, "--limit", fmt.Sprint(limit), "--json")
	if err != nil {
		return ReadResult{}, err
	}
	trimmed := bytes.TrimSpace(out)
	res, parseErr := unwrapEnvelope(trimmed)
	if parseErr != nil {
		return ReadResult{Text: string(trimmed)}, nil
	}
	var entriesRaw json.RawMessage
	if entriesVal, ok := res["entries"]; ok && entriesVal != nil {
		if b, mErr := json.Marshal(entriesVal); mErr == nil {
			entriesRaw = b
		}
	} else if msgsVal, ok := res["messages"]; ok && msgsVal != nil {
		if b, mErr := json.Marshal(msgsVal); mErr == nil {
			entriesRaw = b
		}
	}
	return ReadResult{
		State:   firstString(res, "state", "turnState"),
		Entries: entriesRaw,
		Text:    firstString(res, "text", "transcript"),
		Raw:     append(json.RawMessage(nil), trimmed...),
	}, nil
}

func (c *Client) SendMail(ctx context.Context, opts MailOptions) (MailResult, error) {
	if strings.TrimSpace(opts.To) == "" {
		return MailResult{}, errors.New("recipient (--to) is required")
	}
	subject := strings.TrimSpace(opts.Subject)
	if subject == "" {
		subject = "orca-projects message"
	}
	mailType := strings.TrimSpace(opts.Type)
	if mailType == "" {
		mailType = "handoff"
	}
	if c.TempDir != "" {
		_ = os.MkdirAll(c.TempDir, 0700)
	}
	tmp, err := os.CreateTemp(c.TempDir, ".orca-mail-*.txt")
	if err != nil {
		return MailResult{}, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.WriteString(opts.Body); err != nil {
		tmp.Close()
		return MailResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return MailResult{}, err
	}

	args := []string{
		"orchestration", "send",
		"--to", strings.TrimSpace(opts.To),
		"--subject", subject,
		"--body-file", tmpPath,
		"--type", mailType,
	}
	if strings.TrimSpace(opts.Chat) != "" {
		args = append(args, "--chat", strings.TrimSpace(opts.Chat))
	}
	args = append(args, "--json")

	out, err := c.run(ctx, args...)
	if err != nil {
		// External daemons (such as orca-projectsd under LaunchAgent) have no ORCA_TERMINAL_HANDLE,
		// so `orca orchestration send` fails with no_active_sender_terminal. Fall back to `orca agent send`
		// against the bot's Home Chat session ID resolved via `orca bot chats`.
		target := strings.TrimSpace(opts.To)
		var failure struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if strings.HasPrefix(target, "bot:") && json.Unmarshal(out, &failure) == nil && failure.Error.Code == "no_active_sender_terminal" {
			chatSID, cErr := c.ResolveBotChatSessionID(ctx, target, opts.Chat)
			if cErr != nil {
				return MailResult{}, cErr
			}
			text := opts.Body
			if subject != "" && !strings.Contains(text, subject) {
				text = fmt.Sprintf("【%s】\n%s", subject, text)
			}
			return c.AgentSend(ctx, chatSID, text)
		}
		return MailResult{}, err
	}
	res, parseErr := unwrapEnvelope(out)
	if parseErr != nil {
		return MailResult{Raw: append(json.RawMessage(nil), bytes.TrimSpace(out)...)}, parseErr
	}
	msgID := firstString(res, "id", "messageId", "message_id")
	if msgID == "" {
		if msgObj := subMap(res, "message"); msgObj != nil {
			msgID = firstString(msgObj, "id", "messageId")
		}
	}
	return MailResult{
		MessageID: msgID,
		Raw:       append(json.RawMessage(nil), bytes.TrimSpace(out)...),
	}, nil
}

func (c *Client) DefaultModelForAgent(ctx context.Context, agent string) (string, error) {
	ag := strings.TrimSpace(agent)
	if ag == "" {
		return "", errors.New("empty agent for model lookup")
	}
	out, err := c.run(ctx, "agent", "models", "--agent", ag, "--json")
	if err != nil {
		return "", err
	}
	res, err := unwrapEnvelope(out)
	if err != nil {
		return "", err
	}
	models, ok := res["models"].([]any)
	if !ok || len(models) == 0 {
		return "", fmt.Errorf("no models listed for agent %q", ag)
	}
	var firstID string
	for _, item := range models {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			continue
		}
		id := firstString(m, "id")
		if id == "" {
			continue
		}
		if firstID == "" {
			firstID = id
		}
		if isDef, _ := m["isDefault"].(bool); isDef {
			return id, nil
		}
	}
	if firstID == "" {
		return "", fmt.Errorf("no valid model ID found for agent %q", ag)
	}
	return firstID, nil
}

func (c *Client) BotToolsAdd(ctx context.Context, botName, toolName, target string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("empty MCP server target")
	}
	args := []string{"bot", "tools", "add", strings.TrimSpace(target)}
	if strings.TrimSpace(toolName) != "" {
		args = append(args, "--name", strings.TrimSpace(toolName))
	}
	if strings.TrimSpace(botName) != "" {
		args = append(args, "--bot", strings.TrimSpace(botName))
	}
	args = append(args, "--json")
	out, err := c.run(ctx, args...)
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

func (c *Client) isRealMacAppBin() bool {
	if strings.TrimSpace(os.Getenv("ORCA_SKIP_OS_OPEN")) == "1" {
		return false
	}
	if c.Bin == "" {
		return strings.TrimSpace(os.Getenv("ORCA_BIN")) == "" || strings.TrimSpace(os.Getenv("ORCA_BIN")) == DefaultMacAppOrcaBin
	}
	return c.Bin == DefaultMacAppOrcaBin
}

func (c *Client) OpenApp(ctx context.Context) error {
	out, err := c.run(ctx, "open", "--json")
	if err == nil {
		_, err = unwrapEnvelope(out)
	}
	if runtime.GOOS == "darwin" && c.isRealMacAppBin() {
		_ = exec.CommandContext(ctx, "open", "-a", "Orca").Run()
	}
	return err
}

func (c *Client) WorktreeActivate(ctx context.Context, worktreePath string) error {
	wt := strings.TrimSpace(worktreePath)
	if wt == "" {
		return errors.New("empty worktree path for activate")
	}
	if !strings.Contains(wt, ":") || strings.HasPrefix(wt, "/") {
		wt = "path:" + wt
	}
	out, err := c.run(ctx, "worktree", "activate", "--worktree", wt, "--json")
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

func (c *Client) BotChatOpen(ctx context.Context, botName, preferredChatID string, focus bool) (string, error) {
	bot := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(botName), "bot:"))
	if bot == "" {
		return "", errors.New("empty bot name")
	}
	chatID, err := c.ResolveBotChatSessionID(ctx, bot, preferredChatID)
	if err != nil {
		return "", err
	}
	args := []string{"bot", "chats", "open", chatID, "--bot", bot}
	if focus {
		args = append(args, "--focus")
	}
	args = append(args, "--json")
	out, err := c.run(ctx, args...)
	if err != nil {
		return chatID, err
	}
	_, err = unwrapEnvelope(out)
	return chatID, err
}

func (c *Client) BotLookAroundOff(ctx context.Context, botName string) error {
	bot := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(botName), "bot:"))
	if bot == "" {
		return errors.New("empty bot name")
	}
	out, err := c.run(ctx, "bot", "look-around", "set", "--bot", bot, "--off", "--json")
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

type AutomationSpec struct {
	Name      string
	BotName   string
	Trigger   string
	Timezone  string
	RunsIn    string
	ResultsTo string
	Precheck  string
	Prompt    string
	Enabled   bool
}

type AutomationInfo struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Enabled  bool            `json:"enabled"`
	BotName  string          `json:"bot_name,omitempty"`
	BotID    string          `json:"bot_id,omitempty"`
	Trigger  string          `json:"trigger,omitempty"`
	Precheck string          `json:"precheck,omitempty"`
	Prompt   string          `json:"prompt,omitempty"`
	Raw      json.RawMessage `json:"raw,omitempty"`
}

func parseAutomationMap(m map[string]any) AutomationInfo {
	rawBytes, _ := json.Marshal(m)
	enabled := true
	if b, ok := m["enabled"].(bool); ok {
		enabled = b
	}
	botName := firstString(m, "botName")
	botID := firstString(m, "botId")
	if botSub := subMap(m, "bot"); botSub != nil {
		if botName == "" {
			botName = firstString(botSub, "name", "botName")
		}
		if botID == "" {
			botID = firstString(botSub, "botId", "id")
		}
	} else if s, ok := m["bot"].(string); ok && strings.TrimSpace(s) != "" {
		botName = strings.TrimSpace(s)
	}
	trig := firstString(m, "trigger", "schedule", "cron")
	if trig == "" {
		if schedSub := subMap(m, "schedule"); schedSub != nil {
			trig = firstString(schedSub, "cron", "expression", "trigger", "rrule", "preset")
		}
	}
	pre := firstString(m, "precheck", "precheckCommand")
	if pre == "" {
		if preSub := subMap(m, "precheck"); preSub != nil {
			pre = firstString(preSub, "command", "cmd")
		}
	}
	return AutomationInfo{
		ID:       firstString(m, "id", "automationId"),
		Name:     firstString(m, "name", "title"),
		Enabled:  enabled,
		BotName:  botName,
		BotID:    botID,
		Trigger:  trig,
		Precheck: pre,
		Prompt:   firstString(m, "prompt"),
		Raw:      rawBytes,
	}
}

func (c *Client) AutomationsList(ctx context.Context) ([]AutomationInfo, error) {
	out, err := c.run(ctx, "automations", "list", "--json")
	if err != nil {
		return nil, err
	}
	res, err := unwrapEnvelope(out)
	if err != nil {
		return nil, err
	}
	items, _ := res["automations"].([]any)
	if items == nil {
		items, _ = res["items"].([]any)
	}
	var list []AutomationInfo
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			continue
		}
		info := parseAutomationMap(m)
		if info.ID != "" {
			list = append(list, info)
		}
	}
	return list, nil
}

func (c *Client) AutomationCreate(ctx context.Context, spec AutomationSpec) (string, error) {
	if strings.TrimSpace(spec.Name) == "" {
		return "", errors.New("automation name is required")
	}
	if strings.TrimSpace(spec.BotName) == "" {
		return "", errors.New("automation bot name is required")
	}
	if strings.TrimSpace(spec.Trigger) == "" {
		return "", errors.New("automation trigger is required")
	}
	if strings.TrimSpace(spec.Prompt) == "" {
		return "", errors.New("automation prompt is required")
	}
	args := []string{
		"automations", "create",
		"--name", strings.TrimSpace(spec.Name),
		"--bot", strings.TrimSpace(spec.BotName),
		"--trigger", strings.TrimSpace(spec.Trigger),
		"--prompt", spec.Prompt,
	}
	if strings.TrimSpace(spec.Timezone) != "" {
		args = append(args, "--timezone", strings.TrimSpace(spec.Timezone))
	}
	if strings.TrimSpace(spec.RunsIn) != "" {
		args = append(args, "--runs-in", strings.TrimSpace(spec.RunsIn))
	}
	if strings.TrimSpace(spec.ResultsTo) != "" {
		args = append(args, "--results-to", strings.TrimSpace(spec.ResultsTo))
	}
	if strings.TrimSpace(spec.Precheck) != "" {
		args = append(args, "--precheck", spec.Precheck)
	}
	if spec.Enabled {
		args = append(args, "--enabled")
	} else {
		args = append(args, "--disabled")
	}
	args = append(args, "--json")

	out, err := c.run(ctx, args...)
	if err != nil {
		return "", err
	}
	res, err := unwrapEnvelope(out)
	if err != nil {
		return "", err
	}
	id := firstString(res, "id", "automationId")
	if id == "" {
		if sub := subMap(res, "automation"); sub != nil {
			id = firstString(sub, "id", "automationId")
		}
	}
	return id, nil
}

func (c *Client) AutomationEdit(ctx context.Context, id string, spec AutomationSpec) error {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return errors.New("automation id is required")
	}
	args := []string{"automations", "edit", cleanID}
	if strings.TrimSpace(spec.Name) != "" {
		args = append(args, "--name", strings.TrimSpace(spec.Name))
	}
	if strings.TrimSpace(spec.Trigger) != "" {
		args = append(args, "--trigger", strings.TrimSpace(spec.Trigger))
	}
	if strings.TrimSpace(spec.Timezone) != "" {
		args = append(args, "--timezone", strings.TrimSpace(spec.Timezone))
	}
	if strings.TrimSpace(spec.RunsIn) != "" {
		args = append(args, "--runs-in", strings.TrimSpace(spec.RunsIn))
	}
	if strings.TrimSpace(spec.ResultsTo) != "" {
		args = append(args, "--results-to", strings.TrimSpace(spec.ResultsTo))
	}
	if spec.Precheck != "" {
		args = append(args, "--precheck", spec.Precheck)
	}
	if strings.TrimSpace(spec.Prompt) != "" {
		args = append(args, "--prompt", spec.Prompt)
	}
	if spec.Enabled {
		args = append(args, "--enabled")
	} else {
		args = append(args, "--disabled")
	}
	args = append(args, "--json")

	out, err := c.run(ctx, args...)
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}
