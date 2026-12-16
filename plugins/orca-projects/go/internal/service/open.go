package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/u-ichi/orca-projects/internal/binding"
	"github.com/u-ichi/orca-projects/internal/store"
)

type OpenTargetParams struct {
	Project string
	Target  string
}

type OpenTargetResponse struct {
	Kind          string `json:"kind"` // "thread", "coordinator", or "closed_thread_fallback"
	Project       string `json:"project"`
	URI           string `json:"uri"`
	ThreadID      string `json:"thread_id,omitempty"`
	WorktreePath  string `json:"worktree_path,omitempty"`
	BotName       string `json:"bot_name,omitempty"`
	OrcaSessionID string `json:"orca_session_id,omitempty"`
}

func isProjectCoordinatorURI(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "coordinator" {
		return "", trimmed == "coordinator"
	}
	if !strings.HasPrefix(trimmed, "orca://project/") {
		return "", false
	}
	rest := strings.Trim(strings.TrimPrefix(trimmed, "orca://project/"), "/")
	if rest == "" || strings.Contains(rest, "/") {
		return "", false
	}
	slug, err := store.ValidateProjectSlug(rest)
	if err != nil {
		return "", false
	}
	return slug, true
}

func (svc *Service) openCoordinatorChat(ctx context.Context, proj *store.ProjectRecord, kind string) (*OpenTargetResponse, error) {
	if proj == nil {
		return nil, errors.New("nil project")
	}
	var chatID string
	if strings.TrimSpace(proj.BotName) != "" {
		cid, err := svc.Orca.BotChatOpen(ctx, proj.BotName, "", true)
		if err == nil {
			chatID = cid
		}
	}
	if err := svc.Orca.OpenApp(ctx); err != nil && chatID == "" {
		return nil, err
	}
	return &OpenTargetResponse{
		Kind:          kind,
		Project:       proj.Name,
		URI:           proj.URI,
		BotName:       proj.BotName,
		OrcaSessionID: chatID,
	}, nil
}

// OpenTarget activates the requested Orca thread worktree (orca://project/<p>/thread/<id>)
// or opens the project's coordinator Bot Home Chat (orca://project/<p>) in Orca.app.
func (svc *Service) OpenTarget(ctx context.Context, p OpenTargetParams) (*OpenTargetResponse, error) {
	target := strings.TrimSpace(p.Target)
	if slug, isCoord := isProjectCoordinatorURI(target); isCoord {
		if slug == "" {
			var err error
			slug, err = store.ValidateProjectSlug(p.Project)
			if err != nil {
				return nil, err
			}
		}
		proj, err := svc.Store.GetProject(slug)
		if err != nil {
			return nil, err
		}
		return svc.openCoordinatorChat(ctx, proj, "coordinator")
	}
	if target == "" && strings.TrimSpace(p.Project) != "" {
		proj, err := svc.Store.GetProject(p.Project)
		if err != nil {
			return nil, err
		}
		return svc.openCoordinatorChat(ctx, proj, "coordinator")
	}

	projSlug, threadID, err := store.ResolveThreadRef(p.Project, target)
	if err != nil {
		return nil, err
	}
	var rec *store.ThreadRecord
	if err := svc.Store.WithLock(func() error {
		t, gErr := svc.Store.GetThreadUnlocked(projSlug, threadID)
		rec = t
		return gErr
	}); err != nil {
		return nil, err
	}

	wtPath := strings.TrimSpace(rec.WorktreePath)
	if wtPath != "" && !rec.WorktreeRemoved {
		if info, statErr := os.Stat(wtPath); statErr == nil && info.IsDir() {
			if err := svc.Orca.WorktreeActivate(ctx, wtPath); err != nil {
				return nil, err
			}
			_ = svc.Orca.OpenApp(ctx)
			return &OpenTargetResponse{
				Kind:          "thread",
				Project:       rec.Project,
				URI:           rec.URI,
				ThreadID:      rec.ID,
				WorktreePath:  wtPath,
				OrcaSessionID: rec.OrcaSessionID,
			}, nil
		}
	}

	if proj, pErr := svc.Store.GetProject(projSlug); pErr == nil && proj != nil && strings.TrimSpace(proj.BotName) != "" {
		resp, cErr := svc.openCoordinatorChat(ctx, proj, "closed_thread_fallback")
		if cErr == nil {
			resp.ThreadID = rec.ID
			return resp, nil
		}
	}
	return nil, fmt.Errorf("thread %s worktree %q is no longer available", rec.URI, wtPath)
}

func isExecutableRegularFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0
}

func resolveOrcaProjectsBinary() string {
	if env := strings.TrimSpace(os.Getenv("U1_ORCA_PROJECTS_BIN")); isExecutableRegularFile(env) {
		return env
	}
	if home := binding.HomeDir(); home != "" {
		cand := filepath.Join(home, ".local", "bin", "orca-projects")
		if isExecutableRegularFile(cand) {
			return cand
		}
	}
	if exe, err := os.Executable(); err == nil && isExecutableRegularFile(exe) && !strings.HasSuffix(exe, ".test") {
		return exe
	}
	return ""
}

func resolveAgentHostBinary() string {
	if env, ok := os.LookupEnv("U1_AGENT_HOST_BIN"); ok {
		trimmed := strings.TrimSpace(env)
		if isExecutableRegularFile(trimmed) {
			return trimmed
		}
		return ""
	}
	if home := binding.HomeDir(); home != "" {
		for _, cand := range []string{
			filepath.Join(home, "Library", "Application Support", "agent-host", "bin", "agent-host"),
			filepath.Join(home, ".local", "bin", "agent-host"),
		} {
			if isExecutableRegularFile(cand) {
				return cand
			}
		}
	}
	return ""
}

type managedCommandServer struct {
	Name    string
	Command string
	Args    []string
}

func defaultBotCommandServers() []managedCommandServer {
	var out []managedCommandServer
	if orcaProjectsBin := resolveOrcaProjectsBinary(); orcaProjectsBin != "" {
		out = append(out, managedCommandServer{
			Name:    "orca-projects",
			Command: orcaProjectsBin,
			Args:    []string{"mcp"},
		})
	}
	if agentHostBin := resolveAgentHostBinary(); agentHostBin != "" {
		out = append(out,
			managedCommandServer{
				Name:    "publicar_u-kt_com",
				Command: agentHostBin,
				Args:    []string{"publicar-mcp", "stdio", "publicar.u-kt.com"},
			},
			managedCommandServer{
				Name:    "publicar_clinial_co_jp",
				Command: agentHostBin,
				Args:    []string{"publicar-mcp", "stdio", "publicar.clinial.co.jp"},
			},
		)
	}
	return out
}

// syncBotToolsJSON preserves all existing OAuth/URL servers (including credentials such as tazuna)
// in <botDir>/.orca/bot-tools.json while idempotently upserting command-based standard MCP servers
// (orca-projects, publicar_u-kt_com, publicar_clinial_co_jp) when the file or .orca dir exists or tools are present.
func syncBotToolsJSON(botDir string) error {
	orcaMetaDir := filepath.Join(botDir, ".orca")
	toolsPath := filepath.Join(orcaMetaDir, "bot-tools.json")
	managed := defaultBotCommandServers()
	if len(managed) == 0 {
		return nil
	}

	raw, err := os.ReadFile(toolsPath)
	fileExists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !fileExists {
		// Only auto-create .orca/bot-tools.json when .orca/ already exists or bot.json exists (real Orca bot folder).
		_, orcaDirErr := os.Stat(orcaMetaDir)
		_, botJSONErr := os.Stat(filepath.Join(botDir, "bot.json"))
		if orcaDirErr != nil && botJSONErr != nil {
			return nil
		}
	}

	doc := map[string]any{}
	if fileExists && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("parse %s: %w", toolsPath, err)
		}
	}
	var servers []map[string]any
	if existingList, ok := doc["servers"].([]any); ok {
		for _, item := range existingList {
			if m, ok := item.(map[string]any); ok && m != nil {
				servers = append(servers, m)
			}
		}
	}

	changed := !fileExists
	for _, want := range managed {
		foundIdx := -1
		for i, srv := range servers {
			if n, _ := srv["name"].(string); strings.TrimSpace(n) == want.Name {
				foundIdx = i
				break
			}
		}
		entry := map[string]any{
			"name":    want.Name,
			"command": want.Command,
			"args":    want.Args,
		}
		if foundIdx >= 0 {
			cur := servers[foundIdx]
			// Do not overwrite if user explicitly configured a URL/OAuth server under this name.
			if urlVal, _ := cur["url"].(string); strings.TrimSpace(urlVal) != "" {
				continue
			}
			curCmd, _ := cur["command"].(string)
			curArgsRaw, _ := json.Marshal(cur["args"])
			wantArgsRaw, _ := json.Marshal(want.Args)
			if curCmd != want.Command || !bytes.Equal(curArgsRaw, wantArgsRaw) {
				servers[foundIdx] = entry
				changed = true
			}
		} else {
			servers = append(servers, entry)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	doc["servers"] = servers
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return store.WriteBytesAtomic(toolsPath, encoded, 0600)
}
