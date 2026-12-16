package orcacli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	tempOrcaHomePattern = regexp.MustCompile(`^\.orca-[0-9a-f]{8}$`)
	unixDialChdirMu     sync.Mutex
)

type orcaRuntimeMetadata struct {
	AuthToken  json.RawMessage `json:"authToken"`
	Transports []struct {
		Kind     string `json:"kind"`
		Endpoint string `json:"endpoint"`
	} `json:"transports"`
}

type BotEnsureOptions struct {
	Name           string
	Agent          string
	Model          string
	Effort         string
	PermissionMode string
}

type BotRecord struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Folder         string `json:"folder"`
	Agent          string `json:"agent"`
	PermissionMode string `json:"permissionMode,omitempty"`
	ChatSessionID  string `json:"chatSessionId,omitempty"`
	Dir            string `json:"dir,omitempty"`
	Created        bool   `json:"created,omitempty"`
}

// ResolveUserDataDir returns the active Orca userData directory, preferring explicit
// ORCA_USER_DATA_PATH, then the standard macOS/Linux userData directory when present,
// and falling back to ~/orca-home/userdata only when the standard directory does not exist.
func ResolveUserDataDir() string {
	if env := strings.TrimSpace(os.Getenv("ORCA_USER_DATA_PATH")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	var stdDir string
	if runtime.GOOS == "darwin" {
		stdDir = filepath.Join(home, "Library", "Application Support", "orca")
	} else if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		stdDir = filepath.Join(xdg, "orca")
	} else {
		stdDir = filepath.Join(home, ".config", "orca")
	}
	if info, err := os.Stat(stdDir); err == nil && info.IsDir() {
		return stdDir
	}
	headlessDir := filepath.Join(home, "orca-home", "userdata")
	if info, err := os.Stat(headlessDir); err == nil && info.IsDir() {
		return headlessDir
	}
	if runtime.GOOS != "darwin" {
		dotOrca := filepath.Join(home, ".orca")
		if info, err := os.Stat(dotOrca); err == nil && info.IsDir() {
			return dotOrca
		}
	}
	return stdDir
}

// ResolveBotsRoot resolves the bots parent directory matching Orca's internal botsRoot() rule:
// ORCA_BOTS_DIR overrides everything; standard userData locations map to ~/.orca/bots;
// custom ORCA_USER_DATA_PATH locations map to <userData>/bots.
func ResolveBotsRoot(userDataDir string) string {
	if env := strings.TrimSpace(os.Getenv("ORCA_BOTS_DIR")); env != "" {
		return env
	}
	home, _ := os.UserHomeDir()
	if strings.TrimSpace(userDataDir) == "" {
		userDataDir = ResolveUserDataDir()
	}
	if strings.TrimSpace(userDataDir) == "" {
		if home != "" {
			return filepath.Join(home, ".orca", "bots")
		}
		return ""
	}
	cleanUser := strings.ToLower(filepath.Clean(userDataDir))
	if home != "" {
		cleanHome := strings.ToLower(filepath.Clean(home))
		standard := []string{
			filepath.Join(home, "Library", "Application Support", "orca"),
			filepath.Join(home, "Library", "Application Support", "orca-dev"),
			filepath.Join(home, ".config", "orca"),
			filepath.Join(home, ".config", "orca-dev"),
			filepath.Join(home, ".orca"),
		}
		if xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdgData != "" {
			standard = append(standard, filepath.Join(xdgData, "Orca"))
		}
		for _, cand := range standard {
			if cleanUser == strings.ToLower(filepath.Clean(cand)) {
				return filepath.Join(home, ".orca", "bots")
			}
		}
		if strings.ToLower(filepath.Clean(filepath.Dir(userDataDir))) == cleanHome &&
			tempOrcaHomePattern.MatchString(filepath.Base(cleanUser)) {
			return filepath.Join(home, ".orca", "bots")
		}
	}
	return filepath.Join(userDataDir, "bots")
}

func newRPCRequestID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[:4], raw[4:6], raw[6:8], raw[8:10], raw[10:]), nil
}

func dialUnixEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	if len(endpoint) < 100 {
		return d.DialContext(ctx, "unix", endpoint)
	}
	if wd, err := os.Getwd(); err == nil {
		if rel, rErr := filepath.Rel(wd, endpoint); rErr == nil && len(rel) < 100 {
			return d.DialContext(ctx, "unix", rel)
		}
	}
	unixDialChdirMu.Lock()
	defer unixDialChdirMu.Unlock()
	wd, err := os.Getwd()
	if err != nil {
		return d.DialContext(ctx, "unix", endpoint)
	}
	if cErr := os.Chdir(filepath.Dir(endpoint)); cErr != nil {
		return d.DialContext(ctx, "unix", endpoint)
	}
	defer func() { _ = os.Chdir(wd) }()
	return d.DialContext(ctx, "unix", filepath.Base(endpoint))
}

// CallRPC invokes a JSON-RPC method directly on the local Orca runtime's Unix domain socket.
func (c *Client) CallRPC(ctx context.Context, method string, params any, target any) error {
	userDataDir := ResolveUserDataDir()
	if userDataDir == "" {
		return errors.New("cannot resolve Orca userData directory")
	}
	metaPath := filepath.Join(userDataDir, "orca-runtime.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", metaPath, err)
	}
	var meta orcaRuntimeMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return fmt.Errorf("parse %s: %w", metaPath, err)
	}
	var endpoint string
	for _, tr := range meta.Transports {
		if tr.Kind == "unix" && strings.TrimSpace(tr.Endpoint) != "" {
			endpoint = strings.TrimSpace(tr.Endpoint)
			break
		}
	}
	if endpoint == "" {
		return fmt.Errorf("no unix socket transport in %s", metaPath)
	}

	callCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	conn, err := dialUnixEndpoint(callCtx, endpoint)
	if err != nil {
		return fmt.Errorf("dial Orca unix socket %s: %w", endpoint, err)
	}
	defer conn.Close()
	if dl, ok := callCtx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	reqID, err := newRPCRequestID()
	if err != nil {
		return err
	}
	req := struct {
		ID        string          `json:"id"`
		AuthToken json.RawMessage `json:"authToken,omitempty"`
		Method    string          `json:"method"`
		Params    any             `json:"params"`
	}{
		ID:        reqID,
		AuthToken: meta.AuthToken,
		Method:    method,
		Params:    params,
	}
	enc := json.NewEncoder(conn)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(req); err != nil {
		return fmt.Errorf("send Orca RPC %s: %w", method, err)
	}

	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if len(line) == 0 && err != nil {
		return fmt.Errorf("read Orca RPC %s response: %w", method, err)
	}
	var reply struct {
		ID     string          `json:"id"`
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Detail  string `json:"detail"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		return fmt.Errorf("decode Orca RPC %s response: %w", method, err)
	}
	if reply.ID != reqID {
		return fmt.Errorf("mismatched Orca RPC %s reply id %q (want %q)", method, reply.ID, reqID)
	}
	if !reply.OK {
		if reply.Error != nil {
			for _, msg := range []string{reply.Error.Message, reply.Error.Detail, reply.Error.Code} {
				if strings.TrimSpace(msg) != "" {
					return fmt.Errorf("orca rpc %s: %s", method, strings.TrimSpace(msg))
				}
			}
		}
		return fmt.Errorf("orca rpc %s returned ok=false", method)
	}
	if target != nil && len(reply.Result) > 0 && string(reply.Result) != "null" {
		if err := json.Unmarshal(reply.Result, target); err != nil {
			return fmt.Errorf("unmarshal Orca RPC %s result: %w", method, err)
		}
	}
	return nil
}

func (c *Client) probeRuntime(ctx context.Context) error {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return c.CallRPC(probeCtx, "bots.list", map[string]any{"withoutChats": true}, nil)
}

// EnsureRuntime verifies that the local Orca runtime socket responds, launching Orca once via
// `orca open` if it is not yet running and polling until the socket becomes ready.
func (c *Client) EnsureRuntime(ctx context.Context) error {
	if err := c.probeRuntime(ctx); err == nil {
		return nil
	}
	openErr := c.OpenApp(ctx)
	timeout := c.StartupTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		if err := c.probeRuntime(ctx); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if openErr != nil {
		return fmt.Errorf("orca runtime not ready (%v; open error: %w)", lastErr, openErr)
	}
	return fmt.Errorf("orca runtime not ready after %s: %w", timeout, lastErr)
}

// ListBotsRPC returns all bots configured in the local Orca runtime.
func (c *Client) ListBotsRPC(ctx context.Context) ([]BotRecord, error) {
	var resp struct {
		Bots []BotRecord `json:"bots"`
	}
	if err := c.CallRPC(ctx, "bots.list", map[string]any{"withoutChats": true}, &resp); err != nil {
		return nil, err
	}
	botsRoot := ResolveBotsRoot(ResolveUserDataDir())
	for i := range resp.Bots {
		folder := strings.TrimSpace(resp.Bots[i].Folder)
		if folder == "" {
			folder = strings.TrimSpace(resp.Bots[i].Name)
		}
		if botsRoot != "" && folder != "" {
			resp.Bots[i].Dir = filepath.Join(botsRoot, folder)
		}
	}
	return resp.Bots, nil
}

func matchBotRecord(bots []BotRecord, selector string) *BotRecord {
	clean := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(selector), "bot:"))
	if clean == "" {
		return nil
	}
	for i := range bots {
		if bots[i].ID == clean || strings.EqualFold(bots[i].Name, clean) || strings.EqualFold(bots[i].Folder, clean) {
			return &bots[i]
		}
	}
	return nil
}

// OpenBotHomeChatRPC opens or initializes a Bot's owner Home Chat session via `bots.chat.open`,
// allowing headless notifications to reach auto-provisioned bots before any GUI window has been opened.
func (c *Client) OpenBotHomeChatRPC(ctx context.Context, botSelector string) (string, error) {
	bots, err := c.ListBotsRPC(ctx)
	if err != nil {
		return "", err
	}
	matched := matchBotRecord(bots, botSelector)
	if matched == nil || strings.TrimSpace(matched.ID) == "" {
		return "", fmt.Errorf("bot %q not found in Orca runtime", botSelector)
	}
	var resp struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.CallRPC(ctx, "bots.chat.open", map[string]any{"botId": matched.ID}, &resp); err != nil {
		return "", err
	}
	sid := StripSessionPrefix(resp.SessionID)
	if sid == "" {
		return "", fmt.Errorf("bots.chat.open returned empty sessionId for bot %q", matched.Name)
	}
	return sid, nil
}

// BotSet configures a bot's default model and/or reasoning effort via `orca bot set`.
func (c *Client) BotSet(ctx context.Context, botName, model, effort string) error {
	bot := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(botName), "bot:"))
	if bot == "" {
		return errors.New("empty bot name")
	}
	cleanModel := strings.TrimSpace(model)
	cleanEffort := strings.TrimSpace(effort)
	if cleanModel == "" && cleanEffort == "" {
		return nil
	}
	args := []string{"bot", "set", "--bot", bot}
	if cleanModel != "" {
		args = append(args, "--model", cleanModel)
	}
	if cleanEffort != "" {
		args = append(args, "--effort", cleanEffort)
	}
	args = append(args, "--json")
	out, err := c.run(ctx, args...)
	if err != nil {
		return err
	}
	_, err = unwrapEnvelope(out)
	return err
}

// EnsureBot idempotently creates or updates an Orca Bot over the local Unix socket JSON-RPC
// (`bots.list`, `bots.create` with `takingOver: true`, `bots.update`) and applies model/effort if specified.
func (c *Client) EnsureBot(ctx context.Context, opts BotEnsureOptions) (*BotRecord, error) {
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(opts.Name), "bot:"))
	if name == "" {
		return nil, errors.New("bot name is required")
	}
	agent := strings.TrimSpace(opts.Agent)
	if agent == "" {
		agent = "claude"
	}
	permMode := strings.TrimSpace(opts.PermissionMode)
	if permMode == "" {
		permMode = "full-access"
	}

	if err := c.EnsureRuntime(ctx); err != nil {
		return nil, err
	}
	bots, err := c.ListBotsRPC(ctx)
	if err != nil {
		return nil, err
	}

	var rec BotRecord
	created := false
	if existing := matchBotRecord(bots, name); existing != nil {
		rec = *existing
		updates := map[string]any{}
		if agent != "" && rec.Agent != agent {
			updates["agent"] = agent
		}
		if permMode != "" && rec.PermissionMode != permMode {
			updates["permissionMode"] = permMode
		}
		if len(updates) > 0 {
			var updResp struct {
				Bot *BotRecord `json:"bot"`
			}
			if err := c.CallRPC(ctx, "bots.update", map[string]any{
				"botId":   rec.ID,
				"updates": updates,
			}, &updResp); err != nil {
				return nil, err
			}
			if updResp.Bot != nil {
				rec = *updResp.Bot
			} else {
				rec.Agent = agent
				rec.PermissionMode = permMode
			}
		}
	} else {
		var createResp struct {
			Bot BotRecord `json:"bot"`
		}
		if err := c.CallRPC(ctx, "bots.create", map[string]any{
			"name":           name,
			"agent":          agent,
			"permissionMode": permMode,
			"takingOver":     true,
		}, &createResp); err != nil {
			return nil, err
		}
		rec = createResp.Bot
		if rec.Name == "" {
			rec.Name = name
		}
		if rec.Agent == "" {
			rec.Agent = agent
		}
		created = true
	}

	folder := strings.TrimSpace(rec.Folder)
	if folder == "" {
		folder = strings.TrimSpace(rec.Name)
	}
	rec.Folder = folder
	if botsRoot := ResolveBotsRoot(ResolveUserDataDir()); botsRoot != "" && folder != "" {
		rec.Dir = filepath.Join(botsRoot, folder)
	}
	rec.Created = created

	if strings.TrimSpace(opts.Model) != "" || strings.TrimSpace(opts.Effort) != "" {
		if err := c.BotSet(ctx, rec.Name, opts.Model, opts.Effort); err != nil {
			return &rec, fmt.Errorf("orca bot set %q: %w", rec.Name, err)
		}
	}
	return &rec, nil
}
