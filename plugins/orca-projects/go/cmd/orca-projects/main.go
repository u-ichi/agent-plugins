package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/u-ichi/orca-projects/internal/mcpserver"
	"github.com/u-ichi/orca-projects/internal/orcacli"
	"github.com/u-ichi/orca-projects/internal/service"
	"github.com/u-ichi/orca-projects/internal/store"
)

const usageText = `usage: orca-projects <command> [subcommand] [flags]

commands:
  project create | list | get | update-settings
  thread  start | current | list | read | message | rename | checklist | close
  wakeup  schedule | list | cancel
  mcp
  version`

func main() {
	code, err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func parseMCPFlags(items []string) ([]store.MCPServerSpec, error) {
	var out []store.MCPServerSpec
	for _, raw := range items {
		idx := strings.IndexByte(raw, '=')
		if idx <= 0 || idx == len(raw)-1 {
			return nil, fmt.Errorf("invalid --mcp-add %q (expected <name>=<url|command>)", raw)
		}
		out = append(out, store.MCPServerSpec{
			Name:   strings.TrimSpace(raw[:idx]),
			Target: strings.TrimSpace(raw[idx+1:]),
		})
	}
	return out, nil
}

func isKnownEffortToken(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "-", "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
		return true
	default:
		return false
	}
}

func parseAgentDefaultFlags(items []string) (map[string]store.AgentLaunchDefault, error) {
	if len(items) == 0 {
		return nil, nil
	}
	out := make(map[string]store.AgentLaunchDefault, len(items))
	for _, raw := range items {
		idx := strings.IndexByte(raw, '=')
		if idx <= 0 || idx == len(raw)-1 {
			return nil, fmt.Errorf("invalid --agent-default %q (expected <agent>=<model>[:<effort>] or <agent>=-)", raw)
		}
		agentKey := strings.TrimSpace(raw[:idx])
		rhs := strings.TrimSpace(raw[idx+1:])
		if rhs == "-" {
			out[agentKey] = store.AgentLaunchDefault{Model: "-", Effort: "-"}
			continue
		}
		model := rhs
		effort := ""
		if colon := strings.LastIndexByte(rhs, ':'); colon >= 0 {
			candEffort := strings.TrimSpace(rhs[colon+1:])
			if isKnownEffortToken(candEffort) {
				model = strings.TrimSpace(rhs[:colon])
				effort = candEffort
			}
		}
		out[agentKey] = store.AgentLaunchDefault{
			Model:  model,
			Effort: effort,
		}
	}
	return out, nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func openService() (*service.Service, error) {
	st, err := store.Open("")
	if err != nil {
		return nil, err
	}
	return service.New(st, orcacli.NewClient("")), nil
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) (int, error) {
	if len(args) == 0 {
		return 2, errors.New(usageText)
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, mcpserver.ServerVersion)
		return 0, nil
	case "help", "--help", "-h":
		fmt.Fprintln(stdout, usageText)
		return 0, nil
	case "mcp":
		svc, err := openService()
		if err != nil {
			return 1, err
		}
		srv := &mcpserver.Server{Svc: svc}
		if err := srv.Serve(ctx, stdin, stdout); err != nil {
			return 1, err
		}
		return 0, nil
	case "project":
		return runProject(ctx, args[1:], stdout)
	case "thread":
		return runThread(ctx, args[1:], stdout)
	case "wakeup":
		return runWakeup(ctx, args[1:], stdout)
	default:
		return 2, errors.New(usageText)
	}
}

func runProject(ctx context.Context, args []string, stdout io.Writer) (int, error) {
	if len(args) == 0 {
		return 2, errors.New("usage: orca-projects project {create|list|get|update-settings}")
	}
	svc, err := openService()
	if err != nil {
		return 1, err
	}
	sub := args[0]
	fs := flag.NewFlagSet("project "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	switch sub {
	case "list":
		var asJSON bool
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		list, err := svc.Store.ListProjects()
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, map[string]any{"projects": list})
		}
		for _, p := range list {
			fmt.Fprintf(stdout, "%s\t%s\tbot=%s\tcoord=%s\tthread=%s\tsha=%s\n", p.Name, p.URI, p.BotName, p.CoordinatorAgent, p.DefaultThreadAgent, p.AppliedSHA)
		}
		return 0, nil

	case "get":
		var name string
		var asJSON bool
		fs.StringVar(&name, "project", "", "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		if name == "" && fs.NArg() == 1 {
			name = fs.Arg(0)
		}
		p, err := svc.Store.GetProject(name)
		if err != nil {
			return 1, err
		}
		return 0, writeJSON(stdout, p)

	case "create", "update-settings":
		var (
			name, title, configRepo, configProjectDir, configRepoDir string
			botName, coordAgent, threadAgent, defaultRepo, projRoot  string
			threadModel, threadEffort                                string
			inst, instFile, skillsSrc, sha                           string
			mcpAdds, agentDefaultsRaw                                multiFlag
			registerBotTools, asJSON                                 bool
		)
		fs.StringVar(&name, "project", "", "")
		fs.StringVar(&name, "name", "", "")
		fs.StringVar(&title, "title", "", "")
		fs.StringVar(&configRepo, "config-repo", "", "")
		fs.StringVar(&configProjectDir, "config-project-dir", "", "")
		fs.StringVar(&configRepoDir, "config-repo-dir", "", "")
		fs.StringVar(&botName, "bot", "", "")
		fs.StringVar(&coordAgent, "coordinator-agent", "", "")
		fs.StringVar(&threadAgent, "default-thread-agent", "", "")
		fs.StringVar(&threadModel, "default-thread-model", "", "")
		fs.StringVar(&threadEffort, "default-thread-effort", "", "")
		fs.Var(&agentDefaultsRaw, "agent-default", "")
		fs.StringVar(&defaultRepo, "default-repo", "", "")
		fs.StringVar(&projRoot, "projects-root", "", "")
		fs.StringVar(&inst, "instructions", "", "")
		fs.StringVar(&instFile, "instructions-file", "", "")
		fs.StringVar(&skillsSrc, "skills-src", "", "")
		fs.StringVar(&sha, "sha", "", "")
		fs.Var(&mcpAdds, "mcp-add", "")
		fs.BoolVar(&registerBotTools, "register-bot-tools", false, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		specs, err := parseMCPFlags(mcpAdds)
		if err != nil {
			return 2, err
		}
		agentDefaults, err := parseAgentDefaultFlags(agentDefaultsRaw)
		if err != nil {
			return 2, err
		}
		var rec *store.ProjectRecord
		if sub == "create" {
			rec, err = svc.ProjectCreate(ctx, service.CreateProjectParams{
				Name:                name,
				Title:               title,
				ConfigRepo:          configRepo,
				ConfigProjectDir:    configProjectDir,
				ConfigRepoDir:       configRepoDir,
				BotName:             botName,
				CoordinatorAgent:    coordAgent,
				DefaultThreadAgent:  threadAgent,
				DefaultThreadModel:  threadModel,
				DefaultThreadEffort: threadEffort,
				AgentDefaults:       agentDefaults,
				DefaultRepo:         defaultRepo,
				ProjectsRoot:        projRoot,
				Instructions:        inst,
				InstructionsFile:    instFile,
				SkillsSrc:           skillsSrc,
				SHA:                 sha,
				MCPServers:          specs,
				RegisterBotTools:    registerBotTools,
			})
		} else {
			rec, err = svc.ProjectUpdateSettings(ctx, service.UpdateProjectParams{
				Name:                name,
				Title:               title,
				ConfigRepo:          configRepo,
				ConfigProjectDir:    configProjectDir,
				ConfigRepoDir:       configRepoDir,
				BotName:             botName,
				CoordinatorAgent:    coordAgent,
				DefaultThreadAgent:  threadAgent,
				DefaultThreadModel:  threadModel,
				DefaultThreadEffort: threadEffort,
				AgentDefaults:       agentDefaults,
				DefaultRepo:         defaultRepo,
				ProjectsRoot:        projRoot,
				Instructions:        inst,
				InstructionsFile:    instFile,
				SkillsSrc:           skillsSrc,
				SHA:                 sha,
				MCPServers:          specs,
				RegisterBotTools:    registerBotTools,
			})
		}
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "%s\t%s\tsha=%s\n", rec.Name, rec.URI, rec.AppliedSHA)
		return 0, nil
	default:
		return 2, errors.New("usage: orca-projects project {create|list|get|update-settings}")
	}
}

func runThread(ctx context.Context, args []string, stdout io.Writer) (int, error) {
	if len(args) == 0 {
		return 2, errors.New("usage: orca-projects thread {start|current|list|read|message|rename|checklist|close}")
	}
	svc, err := openService()
	if err != nil {
		return 1, err
	}
	sub := args[0]
	fs := flag.NewFlagSet("thread "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	switch sub {
	case "start":
		var (
			project, threadID, title, statusPrefix, goal string
			agent, model, effort, surface                string
			repo, baseBranch, branch, wtName, wtPath     string
			prompt, checklistJSON                        string
			focus, noLaunch, asJSON                      bool
		)
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&threadID, "thread-id", "", "")
		fs.StringVar(&title, "title", "", "")
		fs.StringVar(&statusPrefix, "status-prefix", "", "")
		fs.StringVar(&goal, "goal", "", "")
		fs.StringVar(&agent, "agent", "", "")
		fs.StringVar(&model, "model", "", "")
		fs.StringVar(&effort, "effort", "", "")
		fs.StringVar(&surface, "surface", "", "")
		fs.StringVar(&repo, "repo", "", "")
		fs.StringVar(&baseBranch, "base-branch", "", "")
		fs.StringVar(&branch, "branch", "", "")
		fs.StringVar(&wtName, "worktree-name", "", "")
		fs.StringVar(&wtPath, "worktree-path", "", "")
		fs.StringVar(&prompt, "prompt", "", "")
		fs.StringVar(&checklistJSON, "checklist-json", "", "")
		fs.BoolVar(&focus, "focus", false, "")
		fs.BoolVar(&noLaunch, "no-launch", false, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		var checklist []store.ChecklistItem
		if strings.TrimSpace(checklistJSON) != "" {
			if err := json.Unmarshal([]byte(checklistJSON), &checklist); err != nil {
				return 2, fmt.Errorf("invalid --checklist-json: %w", err)
			}
		}
		rec, err := svc.ThreadStart(ctx, service.StartThreadParams{
			Project:      project,
			ThreadID:     threadID,
			Title:        title,
			StatusPrefix: statusPrefix,
			Goal:         goal,
			Agent:        agent,
			Model:        model,
			Effort:       effort,
			Surface:      surface,
			Repo:         repo,
			BaseBranch:   baseBranch,
			Branch:       branch,
			WorktreeName: wtName,
			WorktreePath: wtPath,
			Prompt:       prompt,
			Checklist:    checklist,
			Focus:        focus,
			NoLaunch:     noLaunch,
		})
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "%s\t%s\tagent=%s\tworktree=%s\n", rec.ID, rec.URI, rec.Agent, rec.WorktreePath)
		return 0, nil

	case "current":
		var cwd string
		var includeInst, asJSON bool
		fs.StringVar(&cwd, "cwd", "", "")
		fs.BoolVar(&includeInst, "include-instructions", false, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		if cwd == "" && fs.NArg() == 1 {
			cwd = fs.Arg(0)
		}
		res, err := svc.ThreadCurrent(service.CurrentThreadParams{
			CWD:                 cwd,
			IncludeInstructions: includeInst,
		})
		if err != nil {
			return 1, err
		}
		_ = asJSON
		return 0, writeJSON(stdout, res)

	case "list":
		var project string
		var includeClosed, noRefresh, asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.BoolVar(&includeClosed, "include-closed", false, "")
		fs.BoolVar(&noRefresh, "no-refresh", false, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		list, err := svc.ThreadList(ctx, project, includeClosed, !noRefresh)
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, map[string]any{"threads": list})
		}
		for _, t := range list {
			fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\n", t.URI, t.State, t.Agent, t.DisplayTitle, t.WorktreePath)
		}
		return 0, nil

	case "read":
		var project, thread string
		var limit int
		var noRefresh, asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&thread, "thread", "", "")
		fs.IntVar(&limit, "limit", 20, "")
		fs.BoolVar(&noRefresh, "no-refresh", false, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		if thread == "" && fs.NArg() == 1 {
			thread = fs.Arg(0)
		}
		res, err := svc.ThreadRead(ctx, project, thread, limit, !noRefresh)
		if err != nil {
			return 1, err
		}
		_ = asJSON
		return 0, writeJSON(stdout, res)

	case "message":
		var project, thread, subject, msg, mailType string
		var toCoord, asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&thread, "thread", "", "")
		fs.StringVar(&subject, "subject", "", "")
		fs.StringVar(&msg, "message", "", "")
		fs.StringVar(&mailType, "type", "handoff", "")
		fs.BoolVar(&toCoord, "to-coordinator", false, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		mailRes, th, err := svc.ThreadMessage(ctx, service.MessageThreadParams{
			Project:       project,
			Thread:        thread,
			Subject:       subject,
			Message:       msg,
			Type:          mailType,
			ToCoordinator: toCoord,
		})
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, map[string]any{"mail": mailRes, "thread": th})
		}
		fmt.Fprintf(stdout, "%s\tmessage_id=%s\n", th.URI, mailRes.MessageID)
		return 0, nil

	case "rename":
		var project, thread, title, statusPrefix string
		var hasPrefix, asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&thread, "thread", "", "")
		fs.StringVar(&title, "title", "", "")
		fs.Func("status-prefix", "", func(v string) error {
			statusPrefix = v
			hasPrefix = true
			return nil
		})
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		rec, err := svc.ThreadRename(ctx, service.RenameThreadParams{
			Project:         project,
			Thread:          thread,
			Title:           title,
			StatusPrefix:    statusPrefix,
			HasStatusPrefix: hasPrefix,
		})
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "%s\t%s\n", rec.URI, rec.DisplayTitle)
		return 0, nil

	case "checklist":
		var project, thread, goal, itemsJSON string
		var hasGoal, asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&thread, "thread", "", "")
		fs.Func("goal", "", func(v string) error {
			goal = v
			hasGoal = true
			return nil
		})
		fs.StringVar(&itemsJSON, "items-json", "", "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		var items []store.ChecklistItem
		if strings.TrimSpace(itemsJSON) != "" {
			if err := json.Unmarshal([]byte(itemsJSON), &items); err != nil {
				return 2, fmt.Errorf("invalid --items-json: %w", err)
			}
		}
		rec, err := svc.ThreadChecklist(service.ChecklistThreadParams{
			Project:   project,
			Thread:    thread,
			Goal:      goal,
			HasGoal:   hasGoal,
			Checklist: items,
		})
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "%s\titems=%d\n", rec.URI, len(rec.Checklist))
		return 0, nil

	case "close":
		var project, thread string
		var unbind, removeWorktree, keepBinding, keepWorktree, force, syncSelf, asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&thread, "thread", "", "")
		fs.BoolVar(&unbind, "unbind", true, "")
		fs.BoolVar(&keepBinding, "keep-binding", false, "")
		fs.BoolVar(&removeWorktree, "remove-worktree", true, "")
		fs.BoolVar(&keepWorktree, "keep-worktree", false, "")
		fs.BoolVar(&force, "force", false, "")
		fs.BoolVar(&syncSelf, "sync", false, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		if !unbind {
			keepBinding = true
		}
		if !removeWorktree {
			keepWorktree = true
		}
		rec, err := svc.ThreadClose(service.CloseThreadParams{
			Project:            project,
			Thread:             thread,
			Unbind:             !keepBinding,
			KeepBinding:        keepBinding,
			RemoveWorktree:     !keepWorktree,
			KeepWorktree:       keepWorktree,
			Force:              force,
			SkipAsyncSelfClose: syncSelf,
		})
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "%s\t%s\n", rec.URI, rec.State)
		return 0, nil

	case "complete-close":
		var project, thread string
		var delayMS int
		var asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&thread, "thread", "", "")
		fs.IntVar(&delayMS, "delay-ms", 0, "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		if delayMS > 0 {
			time.Sleep(time.Duration(delayMS) * time.Millisecond)
		}
		rec, err := svc.CompletePendingClose(ctx, project, thread)
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "%s\t%s\tworktree_removed=%t\n", rec.URI, rec.State, rec.WorktreeRemoved)
		return 0, nil
	default:
		return 2, errors.New("usage: orca-projects thread {start|current|list|read|message|rename|checklist|close}")
	}
}

func runWakeup(ctx context.Context, args []string, stdout io.Writer) (int, error) {
	_ = ctx
	if len(args) == 0 {
		return 2, errors.New("usage: orca-projects wakeup {schedule|list|cancel}")
	}
	svc, err := openService()
	if err != nil {
		return 1, err
	}
	sub := args[0]
	fs := flag.NewFlagSet("wakeup "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	switch sub {
	case "schedule":
		var project, target, thread, bot, botChat, at, subject, msg string
		var asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&target, "target", "", "")
		fs.StringVar(&thread, "thread", "", "")
		fs.StringVar(&bot, "bot", "", "")
		fs.StringVar(&botChat, "bot-chat", "", "")
		fs.StringVar(&at, "at", "", "")
		fs.StringVar(&subject, "subject", "", "")
		fs.StringVar(&msg, "message", "", "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		w, err := svc.ScheduleWakeup(service.ScheduleWakeupParams{
			Project:    project,
			TargetKind: target,
			Thread:     thread,
			BotName:    bot,
			BotChatID:  botChat,
			WakeAt:     at,
			Subject:    subject,
			Message:    msg,
		})
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, w)
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\n", w.ID, w.WakeAt, w.Status)
		return 0, nil

	case "list":
		var project, status string
		var asJSON bool
		fs.StringVar(&project, "project", "", "")
		fs.StringVar(&status, "status", "", "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		list, err := svc.ListWakeups(project, status)
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, map[string]any{"wakeups": list})
		}
		for _, w := range list {
			fmt.Fprintf(stdout, "%s\t%s\t%s\t%s\t%s\n", w.ID, w.Project, w.TargetKind, w.WakeAt, w.Status)
		}
		return 0, nil

	case "cancel":
		var id string
		var asJSON bool
		fs.StringVar(&id, "id", "", "")
		fs.BoolVar(&asJSON, "json", false, "")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		if id == "" && fs.NArg() == 1 {
			id = fs.Arg(0)
		}
		w, err := svc.CancelWakeup(id)
		if err != nil {
			return 1, err
		}
		if asJSON {
			return 0, writeJSON(stdout, w)
		}
		fmt.Fprintf(stdout, "%s\t%s\n", w.ID, w.Status)
		return 0, nil
	default:
		return 2, errors.New("usage: orca-projects wakeup {schedule|list|cancel}")
	}
}
