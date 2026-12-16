package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/u-ichi/orca-projects/internal/agents"
	"github.com/u-ichi/orca-projects/internal/binding"
	"github.com/u-ichi/orca-projects/internal/orcacli"
	"github.com/u-ichi/orca-projects/internal/store"
)

var (
	safeGitArgs = []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "protocol.ext.allow=never",
		"-c", "core.pager=cat",
	}
	nonSlugChars = regexp.MustCompile(`[^a-z0-9-]+`)
)

type Service struct {
	Store        *store.Store
	Orca         *orcacli.Client
	OrcaBotsDir  string
	ProjectsRoot string
	Now          func() time.Time
}

func New(st *store.Store, orca *orcacli.Client) *Service {
	if orca == nil {
		orca = orcacli.NewClient("")
	}
	if st != nil && orca.TempDir == "" {
		orca.TempDir = filepath.Join(st.Root, "tmp")
	}
	botsDir := orcacli.ResolveBotsRoot("")
	projectsRoot := strings.TrimSpace(os.Getenv("ORCA_PROJECTS_REPOS_ROOT"))
	if projectsRoot == "" {
		if home := binding.HomeDir(); home != "" {
			candidate := filepath.Join(home, "agent", "projects")
			if real, err := filepath.EvalSymlinks(candidate); err == nil {
				projectsRoot = real
			} else {
				projectsRoot = candidate
			}
		}
	}
	return &Service{
		Store:        st,
		Orca:         orca,
		OrcaBotsDir:  botsDir,
		ProjectsRoot: projectsRoot,
		Now:          func() time.Time { return time.Now().UTC() },
	}
}

type CreateProjectParams struct {
	Name                string
	Title               string
	ConfigRepo          string
	ConfigProjectDir    string
	ConfigRepoDir       string
	BotName             string
	CoordinatorAgent    string
	DefaultThreadAgent  string
	DefaultThreadModel  string
	DefaultThreadEffort string
	AgentDefaults       map[string]store.AgentLaunchDefault
	DefaultRepo         string
	ProjectsRoot        string
	Instructions        string
	InstructionsFile    string
	SkillsSrc           string
	SHA                 string
	MCPServers          []store.MCPServerSpec
	RegisterBotTools    bool
	EnsureBot           bool
	HourlyMinute        *int
	HourlyEnabled       *bool
	EnsureHourly        bool
}

type UpdateProjectParams struct {
	Name                string
	Title               string
	ConfigRepo          string
	ConfigProjectDir    string
	ConfigRepoDir       string
	BotName             string
	CoordinatorAgent    string
	DefaultThreadAgent  string
	DefaultThreadModel  string
	DefaultThreadEffort string
	AgentDefaults       map[string]store.AgentLaunchDefault
	DefaultRepo         string
	ProjectsRoot        string
	Instructions        string
	InstructionsFile    string
	SkillsSrc           string
	SHA                 string
	MCPServers          []store.MCPServerSpec
	RegisterBotTools    bool
	EnsureBot           bool
	HourlyMinute        *int
	HourlyEnabled       *bool
	EnsureHourly        bool
}

type StartThreadParams struct {
	Project      string
	ThreadID     string
	Title        string
	StatusPrefix string
	Goal         string
	Agent        string
	Model        string
	Effort       string
	Surface      string
	Repo         string
	BaseBranch   string
	Branch       string
	WorktreeName string
	WorktreePath string
	Prompt       string
	Checklist    []store.ChecklistItem
	Focus        bool
	NoLaunch     bool
}

type ReadThreadResponse struct {
	Thread store.ThreadRecord  `json:"thread"`
	Live   *orcacli.LiveAgent  `json:"live,omitempty"`
	Read   *orcacli.ReadResult `json:"read,omitempty"`
}

type MessageThreadParams struct {
	Project       string
	Thread        string
	Subject       string
	Message       string
	Type          string
	ToCoordinator bool
}

type RenameThreadParams struct {
	Project         string
	Thread          string
	Title           string
	StatusPrefix    string
	HasStatusPrefix bool
}

type ChecklistThreadParams struct {
	Project   string
	Thread    string
	Goal      string
	HasGoal   bool
	Checklist []store.ChecklistItem
}

type CloseThreadParams struct {
	Project            string
	Thread             string
	Unbind             bool
	KeepBinding        bool
	RemoveWorktree     bool
	KeepWorktree       bool
	Force              bool
	CallerCWD          string
	SkipAsyncSelfClose bool
}

type CurrentThreadParams struct {
	CWD                 string
	IncludeInstructions bool
}

type CurrentThreadResponse struct {
	Project          string              `json:"project"`
	ProjectURI       string              `json:"project_uri"`
	ProjectTitle     string              `json:"project_title,omitempty"`
	ThreadURI        string              `json:"thread_uri,omitempty"`
	InstructionsPath string              `json:"instructions_path,omitempty"`
	SkillsRoot       string              `json:"skills_root,omitempty"`
	Thread           *store.ThreadRecord `json:"thread,omitempty"`
	Instructions     string              `json:"instructions,omitempty"`
}

type ScheduleWakeupParams struct {
	Project    string
	TargetKind string // "coordinator" or "thread"
	Thread     string
	BotName    string
	BotChatID  string
	WakeAt     string
	Subject    string
	Message    string
}

type TickOptions struct {
	LongTurnThreshold time.Duration
}

type TickReport struct {
	CheckedThreads int                `json:"checked_threads"`
	FiredWakeups   int                `json:"fired_wakeups"`
	Events         []store.WatchEvent `json:"events,omitempty"`
}

func (svc *Service) nowRFC3339() string {
	return svc.Now().UTC().Format(time.RFC3339)
}

func readInstructionsInput(inline, filePath string) (string, bool, error) {
	if strings.TrimSpace(filePath) != "" {
		raw, err := os.ReadFile(strings.TrimSpace(filePath))
		if err != nil {
			return "", false, err
		}
		return string(raw), true, nil
	}
	if inline != "" {
		return inline, true, nil
	}
	return "", false, nil
}

func (svc *Service) ProjectCreate(ctx context.Context, p CreateProjectParams) (*store.ProjectRecord, error) {
	slug, err := store.ValidateProjectSlug(p.Name)
	if err != nil {
		return nil, err
	}
	coordAgent := agents.Claude
	if strings.TrimSpace(p.CoordinatorAgent) != "" {
		coordAgent, err = agents.Normalize(p.CoordinatorAgent)
		if err != nil {
			return nil, fmt.Errorf("coordinator_agent: %w", err)
		}
	}
	threadAgent := coordAgent
	if strings.TrimSpace(p.DefaultThreadAgent) != "" {
		threadAgent, err = agents.Normalize(p.DefaultThreadAgent)
		if err != nil {
			return nil, fmt.Errorf("default_thread_agent: %w", err)
		}
	}
	instText, hasInst, err := readInstructionsInput(p.Instructions, p.InstructionsFile)
	if err != nil {
		return nil, err
	}
	agentDefaults, err := mergeAgentDefaults(nil, p.AgentDefaults)
	if err != nil {
		return nil, err
	}

	now := svc.nowRFC3339()
	var created *store.ProjectRecord
	err = svc.Store.WithLock(func() error {
		existing, _ := svc.Store.GetProjectUnlocked(slug)
		createdAt := now
		if existing != nil {
			createdAt = existing.CreatedAt
		}
		projRoot := strings.TrimSpace(p.ProjectsRoot)
		if projRoot == "" && existing != nil && existing.ProjectsRoot != "" {
			projRoot = existing.ProjectsRoot
		}
		if projRoot == "" {
			projRoot = svc.ProjectsRoot
		}
		rec := &store.ProjectRecord{
			Name:                slug,
			URI:                 store.ProjectURI(slug),
			Title:               strings.TrimSpace(p.Title),
			ConfigRepo:          strings.TrimSpace(p.ConfigRepo),
			ConfigProjectDir:    strings.TrimSpace(p.ConfigProjectDir),
			ConfigRepoDir:       strings.TrimSpace(p.ConfigRepoDir),
			BotName:             strings.TrimSpace(p.BotName),
			CoordinatorAgent:    coordAgent,
			DefaultThreadAgent:  threadAgent,
			DefaultThreadModel:  applyClearableField("", p.DefaultThreadModel),
			DefaultThreadEffort: applyClearableField("", p.DefaultThreadEffort),
			AgentDefaults:       agentDefaults,
			DefaultRepo:         strings.TrimSpace(p.DefaultRepo),
			ProjectsRoot:        projRoot,
			InstructionsPath:    svc.Store.InstructionsFile(slug),
			SkillsRoot:          svc.Store.SkillsDir(slug),
			AppliedSHA:          strings.TrimSpace(p.SHA),
			MCPServers:          mergeMCPSpecs(nil, p.MCPServers),
			CreatedAt:           createdAt,
			UpdatedAt:           now,
		}
		if existing != nil {
			if existing.BotName == rec.BotName {
				rec.BotFolder = existing.BotFolder
			}
			rec.HourlyEnabled = existing.HourlyEnabled
			rec.HourlyMinute = existing.HourlyMinute
			rec.HourlyAutomationID = existing.HourlyAutomationID
		}
		if p.HourlyEnabled != nil {
			en := *p.HourlyEnabled
			rec.HourlyEnabled = &en
		}
		if p.HourlyMinute != nil {
			m := *p.HourlyMinute
			rec.HourlyMinute = &m
		}
		if err := svc.Store.SaveProjectUnlocked(rec); err != nil {
			return err
		}
		if hasInst {
			if err := store.WriteBytesAtomic(rec.InstructionsPath, []byte(instText), 0600); err != nil {
				return err
			}
		} else if _, statErr := os.Stat(rec.InstructionsPath); errors.Is(statErr, os.ErrNotExist) {
			placeholder := fmt.Sprintf("# %s\n", slug)
			if rec.Title != "" {
				placeholder = fmt.Sprintf("# %s\n", rec.Title)
			}
			if err := store.WriteBytesAtomic(rec.InstructionsPath, []byte(placeholder), 0600); err != nil {
				return err
			}
		}
		if err := svc.syncProjectSkills(rec, p.SkillsSrc); err != nil {
			return err
		}
		if err := svc.bindBotAndActiveThreadsUnlocked(rec); err != nil {
			return err
		}
		created = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	if p.EnsureBot && created.BotName != "" {
		ensuredRec, bErr := svc.ensureProjectBot(ctx, created)
		if bErr != nil {
			return created, bErr
		}
		created = ensuredRec
	}
	if p.RegisterBotTools && created.BotName != "" && len(p.MCPServers) > 0 {
		for _, srv := range p.MCPServers {
			if err := svc.Orca.BotToolsAdd(ctx, created.BotName, srv.Name, srv.Target); err != nil {
				return created, fmt.Errorf("register MCP tool %q on bot %q: %w", srv.Name, created.BotName, err)
			}
		}
	}
	if p.EnsureHourly && created.BotName != "" {
		if _, hErr := svc.EnsureHourlyAutomation(ctx, EnsureHourlyParams{Project: created.Name}); hErr != nil {
			return created, fmt.Errorf("ensure hourly automation for %q: %w", created.Name, hErr)
		}
		if refreshed, gErr := svc.Store.GetProject(created.Name); gErr == nil && refreshed != nil {
			created = refreshed
		}
	}
	return created, nil
}

func (svc *Service) ProjectUpdateSettings(ctx context.Context, p UpdateProjectParams) (*store.ProjectRecord, error) {
	slug, err := store.ValidateProjectSlug(p.Name)
	if err != nil {
		return nil, err
	}
	instText, hasInst, err := readInstructionsInput(p.Instructions, p.InstructionsFile)
	if err != nil {
		return nil, err
	}
	var normCoord, normThread string
	if strings.TrimSpace(p.CoordinatorAgent) != "" {
		normCoord, err = agents.Normalize(p.CoordinatorAgent)
		if err != nil {
			return nil, fmt.Errorf("coordinator_agent: %w", err)
		}
	}
	if strings.TrimSpace(p.DefaultThreadAgent) != "" {
		normThread, err = agents.Normalize(p.DefaultThreadAgent)
		if err != nil {
			return nil, fmt.Errorf("default_thread_agent: %w", err)
		}
	}

	now := svc.nowRFC3339()
	var updated *store.ProjectRecord
	err = svc.Store.WithLock(func() error {
		rec, getErr := svc.Store.GetProjectUnlocked(slug)
		if getErr != nil {
			// Allow projects-core2 reflect to initialize or update seamlessly if project record was not pre-created.
			rec = &store.ProjectRecord{
				Name:               slug,
				URI:                store.ProjectURI(slug),
				CoordinatorAgent:   agents.Claude,
				DefaultThreadAgent: agents.Claude,
				ProjectsRoot:       svc.ProjectsRoot,
				InstructionsPath:   svc.Store.InstructionsFile(slug),
				SkillsRoot:         svc.Store.SkillsDir(slug),
				CreatedAt:          now,
			}
		}
		if strings.TrimSpace(p.Title) != "" {
			rec.Title = strings.TrimSpace(p.Title)
		}
		if strings.TrimSpace(p.ConfigRepo) != "" {
			rec.ConfigRepo = strings.TrimSpace(p.ConfigRepo)
		}
		if strings.TrimSpace(p.ConfigProjectDir) != "" {
			rec.ConfigProjectDir = strings.TrimSpace(p.ConfigProjectDir)
		}
		if strings.TrimSpace(p.ConfigRepoDir) != "" {
			rec.ConfigRepoDir = strings.TrimSpace(p.ConfigRepoDir)
		}
		if strings.TrimSpace(p.BotName) != "" {
			nextBot := strings.TrimSpace(p.BotName)
			if rec.BotName != nextBot {
				rec.BotFolder = ""
			}
			rec.BotName = nextBot
		}
		if normCoord != "" {
			rec.CoordinatorAgent = normCoord
		}
		if normThread != "" {
			rec.DefaultThreadAgent = normThread
		}
		rec.DefaultThreadModel = applyClearableField(rec.DefaultThreadModel, p.DefaultThreadModel)
		rec.DefaultThreadEffort = applyClearableField(rec.DefaultThreadEffort, p.DefaultThreadEffort)
		if len(p.AgentDefaults) > 0 {
			mergedDefaults, mErr := mergeAgentDefaults(rec.AgentDefaults, p.AgentDefaults)
			if mErr != nil {
				return mErr
			}
			rec.AgentDefaults = mergedDefaults
		}
		if strings.TrimSpace(p.DefaultRepo) != "" {
			rec.DefaultRepo = strings.TrimSpace(p.DefaultRepo)
		}
		if strings.TrimSpace(p.ProjectsRoot) != "" {
			rec.ProjectsRoot = strings.TrimSpace(p.ProjectsRoot)
		}
		if strings.TrimSpace(p.SHA) != "" {
			rec.AppliedSHA = strings.TrimSpace(p.SHA)
		}
		if len(p.MCPServers) > 0 {
			rec.MCPServers = mergeMCPSpecs(rec.MCPServers, p.MCPServers)
		}
		if p.HourlyEnabled != nil {
			en := *p.HourlyEnabled
			rec.HourlyEnabled = &en
		}
		if p.HourlyMinute != nil {
			m := *p.HourlyMinute
			rec.HourlyMinute = &m
		}
		rec.InstructionsPath = svc.Store.InstructionsFile(slug)
		rec.SkillsRoot = svc.Store.SkillsDir(slug)
		rec.UpdatedAt = now

		if err := svc.Store.SaveProjectUnlocked(rec); err != nil {
			return err
		}
		if hasInst {
			if err := store.WriteBytesAtomic(rec.InstructionsPath, []byte(instText), 0600); err != nil {
				return err
			}
		} else if _, statErr := os.Stat(rec.InstructionsPath); errors.Is(statErr, os.ErrNotExist) {
			placeholder := "# " + slug + "\n"
			if rec.Title != "" {
				placeholder = "# " + rec.Title + "\n"
			}
			if err := store.WriteBytesAtomic(rec.InstructionsPath, []byte(placeholder), 0600); err != nil {
				return err
			}
		}
		if err := svc.syncProjectSkills(rec, p.SkillsSrc); err != nil {
			return err
		}
		if err := svc.bindBotAndActiveThreadsUnlocked(rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	if p.EnsureBot && updated.BotName != "" {
		ensuredRec, bErr := svc.ensureProjectBot(ctx, updated)
		if bErr != nil {
			return updated, bErr
		}
		updated = ensuredRec
	}
	if p.RegisterBotTools && updated.BotName != "" && len(p.MCPServers) > 0 {
		for _, srv := range p.MCPServers {
			if err := svc.Orca.BotToolsAdd(ctx, updated.BotName, srv.Name, srv.Target); err != nil {
				return updated, fmt.Errorf("register MCP tool %q on bot %q: %w", srv.Name, updated.BotName, err)
			}
		}
	}
	if p.EnsureHourly && updated.BotName != "" {
		if _, hErr := svc.EnsureHourlyAutomation(ctx, EnsureHourlyParams{Project: updated.Name}); hErr != nil {
			return updated, fmt.Errorf("ensure hourly automation for %q: %w", updated.Name, hErr)
		}
		if refreshed, gErr := svc.Store.GetProject(updated.Name); gErr == nil && refreshed != nil {
			updated = refreshed
		}
	}
	return updated, nil
}

func applyClearableField(existing, incoming string) string {
	trimmed := strings.TrimSpace(incoming)
	if trimmed == "" {
		return existing
	}
	if trimmed == "-" {
		return ""
	}
	return trimmed
}

func mergeAgentDefaults(existing, incoming map[string]store.AgentLaunchDefault) (map[string]store.AgentLaunchDefault, error) {
	if len(existing) == 0 && len(incoming) == 0 {
		return nil, nil
	}
	out := make(map[string]store.AgentLaunchDefault, len(existing)+len(incoming))
	for k, v := range existing {
		norm, err := agents.Normalize(k)
		if err != nil {
			continue
		}
		if strings.TrimSpace(v.Model) == "" && strings.TrimSpace(v.Effort) == "" {
			continue
		}
		out[norm] = store.AgentLaunchDefault{
			Model:  strings.TrimSpace(v.Model),
			Effort: strings.TrimSpace(v.Effort),
		}
	}
	for k, v := range incoming {
		norm, err := agents.Normalize(k)
		if err != nil {
			return nil, fmt.Errorf("agent_defaults[%s]: %w", k, err)
		}
		prev := out[norm]
		nextModel := applyClearableField(prev.Model, v.Model)
		nextEffort := applyClearableField(prev.Effort, v.Effort)
		if strings.TrimSpace(v.Model) == "-" && strings.TrimSpace(v.Effort) == "" {
			nextEffort = ""
		}
		if nextModel == "" && nextEffort == "" {
			delete(out, norm)
			continue
		}
		out[norm] = store.AgentLaunchDefault{
			Model:  nextModel,
			Effort: nextEffort,
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func formatProjectThreadDefaultsSummary(rec *store.ProjectRecord) string {
	var parts []string
	defAgent := rec.DefaultThreadAgent
	if defAgent == "" {
		defAgent = agents.Claude
	}
	parts = append(parts, fmt.Sprintf("既定エージェント=`%s`", defAgent))
	if rec.DefaultThreadModel != "" {
		parts = append(parts, fmt.Sprintf("標準モデル=`%s`", rec.DefaultThreadModel))
	}
	if rec.DefaultThreadEffort != "" {
		parts = append(parts, fmt.Sprintf("標準effort=`%s`", rec.DefaultThreadEffort))
	}
	if len(rec.AgentDefaults) > 0 {
		keys := make([]string, 0, len(rec.AgentDefaults))
		for k := range rec.AgentDefaults {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var perAgent []string
		for _, k := range keys {
			ad := rec.AgentDefaults[k]
			switch {
			case ad.Model != "" && ad.Effort != "":
				perAgent = append(perAgent, fmt.Sprintf("`%s=%s:%s`", k, ad.Model, ad.Effort))
			case ad.Model != "":
				perAgent = append(perAgent, fmt.Sprintf("`%s=%s`", k, ad.Model))
			case ad.Effort != "":
				perAgent = append(perAgent, fmt.Sprintf("`%s=:%s`", k, ad.Effort))
			}
		}
		if len(perAgent) > 0 {
			parts = append(parts, "エージェント別標準="+strings.Join(perAgent, ", "))
		}
	}
	return strings.Join(parts, " / ")
}

func mergeMCPSpecs(existing, incoming []store.MCPServerSpec) []store.MCPServerSpec {
	if len(existing) == 0 && len(incoming) == 0 {
		return nil
	}
	byName := map[string]store.MCPServerSpec{}
	var order []string
	for _, item := range existing {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		if _, ok := byName[name]; !ok {
			order = append(order, name)
		}
		byName[name] = store.MCPServerSpec{Name: name, Target: strings.TrimSpace(item.Target)}
	}
	for _, item := range incoming {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		if _, ok := byName[name]; !ok {
			order = append(order, name)
		}
		byName[name] = store.MCPServerSpec{Name: name, Target: strings.TrimSpace(item.Target)}
	}
	out := make([]store.MCPServerSpec, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}
	return out
}

func (svc *Service) syncProjectSkills(rec *store.ProjectRecord, explicitSkillsSrc string) error {
	var sources []string
	if strings.TrimSpace(explicitSkillsSrc) != "" {
		sources = append(sources, strings.TrimSpace(explicitSkillsSrc))
	}
	repoDir := strings.TrimSpace(rec.ConfigRepoDir)
	if repoDir == "" && rec.ConfigRepo != "" && svc.ProjectsRoot != "" {
		parts := strings.Split(rec.ConfigRepo, "/")
		candidate := filepath.Join(svc.ProjectsRoot, parts[len(parts)-1])
		if st, err := os.Stat(candidate); err == nil && st.IsDir() {
			repoDir = candidate
		}
	}
	if repoDir != "" {
		pluginMatches, _ := filepath.Glob(filepath.Join(repoDir, "plugins", "*", "skills"))
		slices.Sort(pluginMatches)
		sources = append(sources, pluginMatches...)
		if rec.ConfigProjectDir != "" {
			projSkills := filepath.Join(repoDir, rec.ConfigProjectDir, "skills")
			if st, err := os.Stat(projSkills); err == nil && st.IsDir() {
				sources = append(sources, projSkills)
			}
		}
		siblingFigureDocs := filepath.Join(filepath.Dir(repoDir), "agent-plugins", "plugins", "figure-docs", "skills")
		if st, err := os.Stat(siblingFigureDocs); err == nil && st.IsDir() {
			sources = append(sources, siblingFigureDocs)
		}
	}
	if len(sources) == 0 {
		return os.MkdirAll(rec.SkillsRoot, 0700)
	}

	discovered := map[string]string{}
	for _, src := range sources {
		entries, err := os.ReadDir(src)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		for _, entry := range entries {
			skillDir := filepath.Join(src, entry.Name())
			st, statErr := os.Stat(filepath.Join(skillDir, "SKILL.md"))
			if statErr != nil || !st.Mode().IsRegular() {
				continue
			}
			discovered[entry.Name()] = skillDir
		}
	}

	stageParent := svc.Store.ProjectDir(rec.Name)
	stageDir, err := os.MkdirTemp(stageParent, ".skills-stage-*")
	if err != nil {
		return err
	}
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	names := make([]string, 0, len(discovered))
	for name := range discovered {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := copyDirectoryFiles(discovered[name], filepath.Join(stageDir, name)); err != nil {
			return err
		}
	}
	oldBackup := filepath.Join(stageParent, ".skills-old-"+fmt.Sprint(time.Now().UnixNano()))
	hasExisting := false
	if _, err := os.Lstat(rec.SkillsRoot); err == nil {
		hasExisting = true
		if err := os.Rename(rec.SkillsRoot, oldBackup); err != nil {
			return err
		}
	}
	if err := os.Rename(stageDir, rec.SkillsRoot); err != nil {
		if hasExisting {
			_ = os.Rename(oldBackup, rec.SkillsRoot)
		}
		return err
	}
	cleanupStage = false
	if hasExisting {
		_ = os.RemoveAll(oldBackup)
	}
	return nil
}

func copyDirectoryFiles(srcRoot, dstRoot string) error {
	resolvedRoot, err := filepath.EvalSymlinks(srcRoot)
	if err != nil {
		resolvedRoot = srcRoot
	}
	return filepath.WalkDir(resolvedRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(resolvedRoot, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return os.MkdirAll(target, 0700)
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		perm := os.FileMode(0600)
		if info.Mode()&0111 != 0 {
			perm = 0700
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}

func (svc *Service) ensureProjectBot(ctx context.Context, rec *store.ProjectRecord) (*store.ProjectRecord, error) {
	if rec == nil || strings.TrimSpace(rec.BotName) == "" {
		return rec, nil
	}
	var coordModel, coordEffort string
	if ad, ok := rec.AgentDefaults[rec.CoordinatorAgent]; ok {
		coordModel = strings.TrimSpace(ad.Model)
		coordEffort = strings.TrimSpace(ad.Effort)
	}
	botInfo, err := svc.Orca.EnsureBot(ctx, orcacli.BotEnsureOptions{
		Name:           rec.BotName,
		Agent:          rec.CoordinatorAgent,
		Model:          coordModel,
		Effort:         coordEffort,
		PermissionMode: "full-access",
	})
	if err != nil {
		return rec, fmt.Errorf("ensure bot %q for %q: %w", rec.BotName, rec.Name, err)
	}
	if botInfo.Dir != "" && strings.TrimSpace(os.Getenv("ORCA_BOTS_DIR")) == "" {
		svc.OrcaBotsDir = filepath.Dir(botInfo.Dir)
	}
	var refreshed *store.ProjectRecord
	lockErr := svc.Store.WithLock(func() error {
		cur, gErr := svc.Store.GetProjectUnlocked(rec.Name)
		if gErr != nil {
			return gErr
		}
		changed := false
		if strings.TrimSpace(botInfo.Name) != "" && cur.BotName != strings.TrimSpace(botInfo.Name) {
			cur.BotName = strings.TrimSpace(botInfo.Name)
			changed = true
		}
		if strings.TrimSpace(botInfo.Folder) != "" && cur.BotFolder != strings.TrimSpace(botInfo.Folder) {
			cur.BotFolder = strings.TrimSpace(botInfo.Folder)
			changed = true
		}
		if changed {
			cur.UpdatedAt = svc.nowRFC3339()
			if sErr := svc.Store.SaveProjectUnlocked(cur); sErr != nil {
				return sErr
			}
		}
		if bErr := svc.bindBotAndActiveThreadsUnlocked(cur); bErr != nil {
			return bErr
		}
		refreshed = cur
		return nil
	})
	if lockErr != nil {
		return rec, lockErr
	}
	return refreshed, nil
}

func (svc *Service) bindBotAndActiveThreadsUnlocked(rec *store.ProjectRecord) error {
	coordBundlePath, _, coordBundleContent, threadBundleContent, err := svc.compileRoleBundlesUnlocked(rec)
	if err != nil {
		return err
	}
	botFolder := strings.TrimSpace(rec.BotFolder)
	if botFolder == "" {
		botFolder = strings.TrimSpace(rec.BotName)
	}
	if botFolder != "" && svc.OrcaBotsDir != "" {
		botDir := filepath.Join(svc.OrcaBotsDir, botFolder)
		if st, err := os.Stat(botDir); err == nil && st.IsDir() {
			if _, err := binding.Save(svc.Store.Root, botDir, coordBundlePath, rec.SkillsRoot, rec.Name); err != nil {
				return fmt.Errorf("bind bot directory %s: %w", botDir, err)
			}
			if err := syncBotSoulContext(botDir, rec, coordBundlePath, coordBundleContent); err != nil && !isPermissionDenied(err) {
				return fmt.Errorf("sync bot SOUL.md %s: %w", botDir, err)
			}
			if err := syncBotToolsJSON(botDir); err != nil && !isPermissionDenied(err) {
				return fmt.Errorf("sync bot-tools.json %s: %w", botDir, err)
			}
		}
	}
	threads, err := svc.Store.ListThreadsUnlocked(rec.Name, false)
	if err != nil {
		return err
	}
	for _, th := range threads {
		if th.WorktreePath == "" {
			continue
		}
		if st, err := os.Stat(th.WorktreePath); err == nil && st.IsDir() {
			instBundlePath, iErr := svc.writeThreadInstanceBundle(rec, th.ID, store.ThreadURI(rec.Name, th.ID), th.DisplayTitle, threadBundleContent)
			if iErr != nil {
				return iErr
			}
			dest, bErr := binding.Save(svc.Store.Root, th.WorktreePath, instBundlePath, rec.SkillsRoot, rec.Name)
			if bErr != nil {
				return bErr
			}
			if th.BindingPath != dest {
				thCopy := th
				thCopy.BindingPath = dest
				_ = svc.Store.SaveThreadUnlocked(&thCopy)
			}
		}
	}
	return nil
}

const (
	botSoulContextBegin = "<!-- >>> orca-projects: project-context >>> -->"
	botSoulContextEnd   = "<!-- <<< orca-projects: project-context <<< -->"
)

func isPermissionDenied(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, fs.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "operation not permitted") || strings.Contains(msg, "permission denied")
}

func findPotetoModeSkill(skillsRoot string) (string, string) {
	if skillsRoot != "" {
		p := filepath.Join(skillsRoot, "poteto-mode", "SKILL.md")
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return p, string(b)
		}
	}
	home := binding.HomeDir()
	if home == "" {
		return "", ""
	}
	var roots []string
	for _, dir := range []string{".claude/plugins", ".claude-sub/plugins"} {
		roots = append(roots, filepath.Join(home, dir))
	}
	visited := map[string]bool{}
	var search func(dir string, depth int) (string, string)
	search = func(dir string, depth int) (string, string) {
		if depth > 7 {
			return "", ""
		}
		realDir := dir
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			realDir = r
		}
		if visited[realDir] {
			return "", ""
		}
		visited[realDir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", ""
		}
		for _, e := range entries {
			name := e.Name()
			if name == ".trash" || name == ".git" || name == "node_modules" {
				continue
			}
			child := filepath.Join(dir, name)
			if strings.HasSuffix(filepath.ToSlash(child), "/skills/poteto-mode/SKILL.md") {
				if b, rErr := os.ReadFile(child); rErr == nil && len(b) > 0 {
					return child, string(b)
				}
			}
			st, sErr := os.Stat(child)
			if sErr == nil && st.IsDir() {
				if p, content := search(child, depth+1); p != "" {
					return p, content
				}
			}
		}
		return "", ""
	}
	for _, root := range roots {
		if p, content := search(root, 0); p != "" {
			return p, content
		}
	}
	return "", ""
}

func appendOptionalFileSection(dst *strings.Builder, heading, path string) {
	raw, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	fmt.Fprintf(dst, "\n\n---\n\n<!-- prebundled: %s -->\n## %s\n\n%s", filepath.Base(path), heading, strings.TrimSpace(string(raw)))
}

func (svc *Service) compileRoleBundlesUnlocked(rec *store.ProjectRecord) (coordPath, threadPath, coordContent, threadContent string, err error) {
	baseBytes, rErr := os.ReadFile(rec.InstructionsPath)
	if rErr != nil {
		return rec.InstructionsPath, rec.InstructionsPath, "", "", nil
	}
	baseText := strings.TrimSpace(string(baseBytes))
	potetoPath, potetoText := findPotetoModeSkill(rec.SkillsRoot)
	pstackRoot := ""
	if potetoPath != "" {
		pstackRoot = filepath.Dir(filepath.Dir(filepath.Dir(potetoPath)))
	}
	defaultsSummary := formatProjectThreadDefaultsSummary(rec)

	var coord strings.Builder
	coord.WriteString("<!-- orca-projects compiled coordinator bundle -->\n")
	fmt.Fprintf(&coord, "# %s コーディネーター実行バンドル（事前結合済み）\n\n", rec.Name)
	fmt.Fprintf(&coord, "- 対象プロジェクト: `%s` (`%s`)\n", rec.Title, rec.URI)
	fmt.Fprintf(&coord, "- スキルディレクトリ: `%s`\n", rec.SkillsRoot)
	fmt.Fprintf(&coord, "- 新規スレッドの標準設定: %s（確認は `project_get`、変更は `project_update_settings` の `default_thread_agent`・`default_thread_model`・`default_thread_effort`・`agent_defaults` で即時反映できる）\n", defaultsSummary)
	coord.WriteString("- 高速実行規約: このバンドルにはプロジェクト指示（`current.md`）、`coordinator-rules/SKILL.md`、`orca-coordinator.md`、および `poteto-mode/SKILL.md` が Go によって事前結合されています。会話開始時のこれら個別ファイルの Read や `find ~/.claude/plugins` のシェル実行は一切行わず、新規依頼では即座に `orca-projects` MCP の `thread_start`（既存スレッド確認が必要な場合のみ `thread_list` 1 回）を呼び出してください。\n")
	coord.WriteString("- 画面シンプル化規約: `thread_start` の `prompt` には達成すべき目的・対象・完了条件だけを簡潔に渡し、`<orca-project-thread>` タグや「まず skill を読む」「結合済みファイルを読む」などの内部手順を書かないでください。また利用者が明示していない限り、調査や確認のスレッドに対して `tazuna` の `put_thread_state` などの状態同期まで止めさせる「読み取りのみ」制約を付け足さないでください。HTML 資料・一覧・設計文書の作成をスレッドに依頼するときは、skill「html-artifact」に従いプロジェクトの公開先（指定が無ければ `publicar.u-kt.com`、MCP `publicar_u-kt_com`）へ公開して URL を返すよう依頼し、「一般公開せずローカルファイルのみ」等の制限を付けないでください。チャット画面への応答でも内部 skill 名や読み込みの途中実況は出さず結論から簡潔に答えてください。\n\n")
	coord.WriteString(baseText)
	appendOptionalFileSection(&coord, "事前結合 skill: coordinator-rules", filepath.Join(rec.SkillsRoot, "coordinator-rules", "SKILL.md"))
	appendOptionalFileSection(&coord, "事前結合 reference: orca-coordinator", filepath.Join(rec.SkillsRoot, "coordinator-rules", "references", "orca-coordinator.md"))
	if potetoText != "" {
		fmt.Fprintf(&coord, "\n\n---\n\n<!-- prebundled: %s -->\n## 事前結合 skill: poteto-mode\n\n%s\n", potetoPath, strings.TrimSpace(potetoText))
	} else {
		coord.WriteString("\n\n---\n\n## 事前結合 skill: poteto-mode\n\nこのホスト環境では `poteto-mode/SKILL.md` は未検出（Go で事前探索済みのため `find ~/.claude/plugins` の実行は不要）。\n")
	}

	var th strings.Builder
	th.WriteString("<!-- orca-projects compiled thread bundle -->\n")
	fmt.Fprintf(&th, "# %s スレッド実行バンドル（事前結合済み）\n\n", rec.Name)
	fmt.Fprintf(&th, "- 対象プロジェクト: `%s` (`%s`)\n", rec.Title, rec.URI)
	fmt.Fprintf(&th, "- スキルディレクトリ: `%s`\n", rec.SkillsRoot)
	if pstackRoot != "" {
		fmt.Fprintf(&th, "- pstack パス: `%s`（各 playbook は `%s/skills/poteto-mode/playbooks/<名前>.md`、単独 skill は `%s/skills/<名前>/SKILL.md`、role 別モデル表は `%s/use-pstack/models.md`）\n", pstackRoot, pstackRoot, pstackRoot, rec.SkillsRoot)
	}
	th.WriteString("- 外部モデル委任（delegate）: `models.md` の `codex`・`gemini` role は `agent-host-exec delegate`（`CLAUDE_THREAD_KEY` には自分の `th_…` を指定）をこのスレッドからそのまま実行して動かす。作業一覧と同一モデルの調査サブエージェントは各エージェント標準のツールを使う。\n")
	th.WriteString("- 高速実行規約: このバンドルにはプロジェクト指示（`current.md`）、`thread-rules/SKILL.md`、`orca-thread.md`、`use-pstack/SKILL.md`、および `poteto-mode/SKILL.md` が Go によって事前結合されています。これらの個別ファイルの再 Read や `find ~/.claude/plugins` のシェル実行は行わず、作業内容に合う playbook（または `figure-it-out`）のみ必要に応じて Read して直ちに作業を進めてください。\n")
	th.WriteString("- 画面シンプル化規約: `AGENTS.md` にある使う手順の事前宣言は Orca のスレッドでは行わず、チャット画面への途中発話や最終返信に「まず skill『…』を読みます」「skill『…』に沿って確認します」といった内部 skill 名・playbook 名・原則名・ルールファイル読み取りの途中実況を一切出力しないでください。必要な確認やツール実行は黙って進め、作業結果と結論だけを簡潔に出力してください。自分の `thread_uri` はこのバンドル先頭または `orca-projects` MCP の `thread_current`（引数 `cwd`）で取得し、`tazuna` MCP が使える環境では `put_thread_state` にその `thread_uri` を渡して状態を同期してください。\n\n")
	th.WriteString(baseText)
	appendOptionalFileSection(&th, "事前結合 skill: thread-rules", filepath.Join(rec.SkillsRoot, "thread-rules", "SKILL.md"))
	appendOptionalFileSection(&th, "事前結合 reference: orca-thread", filepath.Join(rec.SkillsRoot, "thread-rules", "references", "orca-thread.md"))
	appendOptionalFileSection(&th, "事前結合 skill: use-pstack", filepath.Join(rec.SkillsRoot, "use-pstack", "SKILL.md"))
	if potetoText != "" {
		fmt.Fprintf(&th, "\n\n---\n\n<!-- prebundled: %s -->\n## 事前結合 skill: poteto-mode\n\n%s\n", potetoPath, strings.TrimSpace(potetoText))
	} else {
		th.WriteString("\n\n---\n\n## 事前結合 skill: poteto-mode\n\nこのホスト環境では `poteto-mode/SKILL.md` は未検出（Go で事前探索済みのため `find ~/.claude/plugins` の実行は不要）。\n")
	}

	coordPath = svc.Store.CoordinatorBundleFile(rec.Name)
	threadPath = svc.Store.ThreadBundleFile(rec.Name)
	coordContent = coord.String()
	threadContent = th.String()
	if err := store.WriteBytesAtomic(coordPath, []byte(coordContent), 0600); err != nil {
		return "", "", "", "", err
	}
	if err := store.WriteBytesAtomic(threadPath, []byte(threadContent), 0600); err != nil {
		return "", "", "", "", err
	}
	return coordPath, threadPath, coordContent, threadContent, nil
}

func syncBotSoulContext(botDir string, rec *store.ProjectRecord, coordBundlePath, coordBundleContent string) error {
	soulPath := filepath.Join(botDir, "SOUL.md")
	existing, err := os.ReadFile(soulPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	title := rec.Name
	if rec.Title != "" {
		title = fmt.Sprintf("%s (%s)", rec.Title, rec.Name)
	}
	var blockBuilder strings.Builder
	blockBuilder.WriteString(botSoulContextBegin + "\n")
	blockBuilder.WriteString("## プロジェクト運営コンテキスト（orca-projects 管理・事前結合済み）\n\n")
	fmt.Fprintf(&blockBuilder, "- 対象プロジェクト: `%s` (`%s`)\n", title, rec.URI)
	blockBuilder.WriteString("- 役割: プロジェクト全体のコーディネーター（PdM）。開発や調査の実作業は自分で抱え込まず、`orca-projects` MCP の `thread_start` で専用作業ツリーのスレッド（`claude`・`codex`・`antigravity`・`pi`）を起動して任せる。\n")
	blockBuilder.WriteString("- tazuna カンバン即時連携: `thread_start` でスレッドを起動したら、同じ応答内で直ちに `tazuna` MCP の `put_thread_state`（`thread_url` に返却された `uri`、`title` に `display_title`、`next=\"claude\"`、対象カードがある場合は `cards` も指定）を呼び、`tazuna` の「実行中」へ即座に登録する。コーディネーターから `thread_close` でスレッドを閉じるときも、先に `tazuna` MCP の `put_thread_state`（`next=\"closed\"`）を呼ぶ。\n")
	fmt.Fprintf(&blockBuilder, "- 事前結合ルール: 下にプロジェクト指示、`coordinator-rules`、`orca-coordinator`、`poteto-mode` がすべて展開済みのため、会話開始時に `%s` や `%s` や `coordinator-rules` を Read したり `find ~/.claude/plugins` を実行したりする必要は一切ない。直ちに `orca-projects` MCP ツールを呼び出して応答せよ。他の個別 skill が必要なときだけ `%s/<skill名>/SKILL.md` を Read する。\n\n", rec.InstructionsPath, coordBundlePath, rec.SkillsRoot)
	if strings.TrimSpace(coordBundleContent) != "" {
		blockBuilder.WriteString(strings.TrimSpace(coordBundleContent) + "\n")
	}
	blockBuilder.WriteString(botSoulContextEnd)
	block := blockBuilder.String()

	text := string(existing)
	var updated string
	if start := strings.Index(text, botSoulContextBegin); start >= 0 {
		if endRel := strings.Index(text[start:], botSoulContextEnd); endRel >= 0 {
			end := start + endRel + len(botSoulContextEnd)
			updated = text[:start] + block + text[end:]
		} else {
			updated = strings.TrimRight(text[:start], "\n") + "\n\n" + block + "\n"
		}
	} else if strings.TrimSpace(text) == "" {
		heading := rec.BotName
		if heading == "" {
			heading = rec.Name
		}
		updated = fmt.Sprintf("# %s\n\n%s\n", heading, block)
	} else {
		updated = strings.TrimRight(text, "\n") + "\n\n" + block + "\n"
	}
	if updated == text {
		return nil
	}
	return store.WriteBytesAtomic(soulPath, []byte(updated), 0644)
}

func (svc *Service) writeThreadInstanceBundle(proj *store.ProjectRecord, threadID, threadURI, threadTitle, threadBundleContent string) (string, error) {
	if strings.TrimSpace(threadBundleContent) == "" {
		bundlePath := svc.Store.ThreadBundleFile(proj.Name)
		if raw, err := os.ReadFile(bundlePath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			threadBundleContent = string(raw)
		} else if rawInst, iErr := os.ReadFile(proj.InstructionsPath); iErr == nil {
			threadBundleContent = string(rawInst)
		}
	}
	cleanTitle := strings.TrimSpace(threadTitle)
	if cleanTitle == "" {
		cleanTitle = threadID
	}
	var out strings.Builder
	out.WriteString("<!-- orca-projects per-thread context -->\n")
	fmt.Fprintf(&out, "このスレッドの URL は %s です。作業を始めるなら、ほかのツールより先に同じ応答で tazuna MCP の put_thread_state（thread_url=%q、title=%q、next=\"claude\"）を呼んで「実行中」に登録してください。ターンを終える前に、必ず tazuna MCP の put_thread_state（thread_url=%q、title=%q）で next を \"owner\"（waiting_for に待つ内容を記載）・\"external\"（check_at 必須）・\"closed\" のいずれかに更新してください。利用者からスレッドを閉じるよう指示されたときは、先に tazuna MCP の put_thread_state（thread_url=%q、title=%q、next=\"closed\"）を呼び、最後に orca-projects MCP の thread_close（thread=%q）を呼んで簡潔に完了を伝えてください（Orca 上のセッションと作業ツリーが自動で閉じられます）。\n\n", threadURI, threadURI, cleanTitle, threadURI, cleanTitle, threadURI, cleanTitle, threadURI)
	fmt.Fprintf(&out, "- project: `%s` (`%s`)\n", proj.Name, proj.URI)
	if proj.Title != "" {
		fmt.Fprintf(&out, "- project_title: `%s`\n", proj.Title)
	}
	fmt.Fprintf(&out, "- thread_id: `%s`\n", threadID)
	fmt.Fprintf(&out, "- thread_uri: `%s`\n", threadURI)
	fmt.Fprintf(&out, "- thread_title: `%s`\n", cleanTitle)
	fmt.Fprintf(&out, "- skills_root: `%s`\n", proj.SkillsRoot)
	claudeProjName := strings.TrimSpace(proj.Title)
	if claudeProjName == "" {
		claudeProjName = proj.Name
	}
	fmt.Fprintf(&out, "- delegate 実行: `agent-host-exec delegate` をこのスレッドからそのまま実行できます（`CLAUDE_PROJECT=%q`、`CLAUDE_THREAD=%q`、`CLAUDE_THREAD_KEY=%q` を指定）。\n", claudeProjName, cleanTitle, threadID)
	out.WriteString("- 資料公開ルール: HTML 資料・一覧・調査結果・設計文書を作成または改訂するときは skill「html-artifact」に従い、標準 MCP で登録済みの `publicar_u-kt_com`（プロジェクト指示に `publicar.clinial.co.jp` の指定があるときは `publicar_clinial_co_jp`）を使って公開し、公開 URL を返信に添えてください。\n")
	out.WriteString("- 応答ルール: 内部 skill 名・playbook 名・原則名やルールファイルを読み取る旨の途中実況はチャット画面に出力せず、作業結果と結論だけを簡潔に出力してください。\n\n")
	out.WriteString(strings.TrimSpace(threadBundleContent))
	out.WriteByte('\n')

	dest := svc.Store.ThreadInstanceBundleFile(proj.Name, threadID)
	if err := store.WriteBytesAtomic(dest, []byte(out.String()), 0600); err != nil {
		return "", err
	}
	return dest, nil
}

func (svc *Service) resolveThreadModelAndEffort(ctx context.Context, proj *store.ProjectRecord, normAgent, explicitModel, explicitEffort string) (string, string) {
	model := strings.TrimSpace(explicitModel)
	effort := strings.TrimSpace(explicitEffort)
	if model == "" {
		if ad, ok := proj.AgentDefaults[normAgent]; ok && strings.TrimSpace(ad.Model) != "" {
			model = strings.TrimSpace(ad.Model)
		} else if (proj.DefaultThreadAgent == "" || normAgent == proj.DefaultThreadAgent) && strings.TrimSpace(proj.DefaultThreadModel) != "" {
			model = strings.TrimSpace(proj.DefaultThreadModel)
		}
	}
	if effort == "" {
		if ad, ok := proj.AgentDefaults[normAgent]; ok && strings.TrimSpace(ad.Effort) != "" {
			effort = strings.TrimSpace(ad.Effort)
		} else if strings.TrimSpace(proj.DefaultThreadEffort) != "" {
			effort = strings.TrimSpace(proj.DefaultThreadEffort)
		}
	}
	if effort != "" && model == "" {
		if defModel, err := svc.Orca.DefaultModelForAgent(ctx, normAgent); err == nil && defModel != "" {
			model = defModel
		}
	}
	return model, effort
}

func slugifySegment(s string) string {
	lower := strings.ToLower(strings.TrimSpace(s))
	cleaned := strings.Trim(nonSlugChars.ReplaceAllString(lower, "-"), "-")
	if cleaned == "" {
		return "task"
	}
	if len(cleaned) > 36 {
		cleaned = strings.Trim(cleaned[:36], "-")
	}
	if cleaned == "" {
		return "task"
	}
	return cleaned
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	return gitOutput(ctx, dir, false, args...)
}

func gitOutput(ctx context.Context, dir string, rejectStderr bool, args ...string) (string, error) {
	full := make([]string, 0, len(safeGitArgs)+len(args))
	full = append(full, safeGitArgs...)
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, msg)
	}
	if rejectStderr && stderr.Len() != 0 {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (svc *Service) prepareIsolatedWorktree(ctx context.Context, projectsRoot, repoSpec, worktreeName, branchName, baseBranch string) (wtPath, actualName, actualBranch string, err error) {
	repoDir := strings.TrimSpace(repoSpec)
	if !filepath.IsAbs(repoDir) {
		parts := strings.Split(repoDir, "/")
		repoDir = filepath.Join(projectsRoot, parts[len(parts)-1])
	}
	st, err := os.Stat(filepath.Join(repoDir, ".git"))
	if err != nil || st == nil {
		return "", "", "", fmt.Errorf("main repository clone not found at %q", repoDir)
	}
	wtParent := filepath.Join(repoDir, ".claude", "worktrees")
	if err := os.MkdirAll(wtParent, 0755); err != nil {
		return "", "", "", err
	}
	if strings.TrimSpace(worktreeName) == "" {
		return "", "", "", errors.New("empty worktree name")
	}
	wtDir := filepath.Join(wtParent, worktreeName)
	if _, err := os.Lstat(wtDir); err == nil {
		return "", "", "", fmt.Errorf("worktree %q already exists at %s", worktreeName, wtDir)
	}
	if _, err := runGit(ctx, repoDir, "clone", "--no-hardlinks", repoDir, wtDir); err != nil {
		_ = os.RemoveAll(wtDir)
		return "", "", "", err
	}
	if originURL, oErr := runGit(ctx, repoDir, "config", "--get", "remote.origin.url"); oErr == nil && originURL != "" {
		if _, sErr := runGit(ctx, wtDir, "remote", "set-url", "origin", originURL); sErr != nil {
			_ = os.RemoveAll(wtDir)
			return "", "", "", sErr
		}
	}
	base := strings.TrimSpace(baseBranch)
	if base == "" {
		base = "main"
	}
	startRef := "HEAD"
	for _, candidate := range []string{"refs/remotes/origin/" + base, "refs/heads/" + base, base, "HEAD"} {
		if _, vErr := runGit(ctx, wtDir, "rev-parse", "--verify", candidate+"^{commit}"); vErr == nil {
			startRef = candidate
			break
		}
	}
	if _, err := runGit(ctx, wtDir, "checkout", "-b", branchName, startRef); err != nil {
		_ = os.RemoveAll(wtDir)
		return "", "", "", err
	}
	return wtDir, worktreeName, branchName, nil
}

func (svc *Service) ThreadStart(ctx context.Context, p StartThreadParams) (*store.ThreadRecord, error) {
	proj, err := svc.Store.GetProject(p.Project)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Title) == "" {
		return nil, errors.New("thread title is required")
	}
	agentRaw := strings.TrimSpace(p.Agent)
	if agentRaw == "" {
		agentRaw = proj.DefaultThreadAgent
	}
	if agentRaw == "" {
		agentRaw = agents.Claude
	}
	normAgent, err := agents.Normalize(agentRaw)
	if err != nil {
		return nil, err
	}

	threadID := strings.TrimSpace(p.ThreadID)
	if threadID == "" {
		threadID, err = store.NewID("th")
		if err != nil {
			return nil, err
		}
	} else if !store.ThreadSlugPattern.MatchString(threadID) {
		return nil, fmt.Errorf("invalid thread ID %q", threadID)
	}

	shortSlug := slugifySegment(p.Title)
	wtName := strings.TrimSpace(p.WorktreeName)
	if wtName == "" {
		wtName = fmt.Sprintf("orca-%s-%s", strings.ReplaceAll(threadID, "_", "-"), shortSlug)
	}
	branchName := strings.TrimSpace(p.Branch)
	if branchName == "" {
		branchName = fmt.Sprintf("claude/%s-%s", shortSlug, threadID[max(0, len(threadID)-6):])
	}

	wtPath := strings.TrimSpace(p.WorktreePath)
	repoName := strings.TrimSpace(p.Repo)
	if repoName == "" {
		repoName = proj.DefaultRepo
	}
	if wtPath == "" {
		if repoName == "" {
			return nil, errors.New("either repo (or project default_repo) or worktree_path is required")
		}
		projectsRoot := proj.ProjectsRoot
		if projectsRoot == "" {
			projectsRoot = svc.ProjectsRoot
		}
		repoDir := strings.TrimSpace(repoName)
		if !filepath.IsAbs(repoDir) {
			parts := strings.Split(repoDir, "/")
			repoDir = filepath.Join(projectsRoot, parts[len(parts)-1])
		}
		if wtInfo, oErr := svc.Orca.WorktreeCreate(ctx, orcacli.WorktreeCreateOptions{
			RepoPath:   repoDir,
			Name:       wtName,
			Branch:     branchName,
			BaseBranch: p.BaseBranch,
		}); oErr == nil && wtInfo.Path != "" {
			wtPath = wtInfo.Path
			if wtInfo.Branch != "" {
				branchName = wtInfo.Branch
			}
		} else {
			wtPath, wtName, branchName, err = svc.prepareIsolatedWorktree(ctx, projectsRoot, repoName, wtName, branchName, p.BaseBranch)
			if err != nil {
				return nil, err
			}
		}
	} else {
		absWT, absErr := filepath.Abs(wtPath)
		if absErr != nil {
			return nil, absErr
		}
		if err := os.MkdirAll(absWT, 0755); err != nil {
			return nil, err
		}
		wtPath = absWT
	}

	displayTitle := store.ComposeDisplayTitle(p.StatusPrefix, p.Title)
	threadURI := store.ThreadURI(proj.Name, threadID)
	threadInstPath, err := svc.writeThreadInstanceBundle(proj, threadID, threadURI, displayTitle, "")
	if err != nil {
		return nil, fmt.Errorf("write thread bundle: %w", err)
	}
	bindPath, err := binding.Save(svc.Store.Root, wtPath, threadInstPath, proj.SkillsRoot, proj.Name)
	if err != nil {
		return nil, fmt.Errorf("bind worktree: %w", err)
	}

	now := svc.nowRFC3339()
	state := "waiting"
	var sessionID, handle string
	var turnStartedAt string

	resolvedModel, resolvedEffort := svc.resolveThreadModelAndEffort(ctx, proj, normAgent, p.Model, p.Effort)
	launchPrompt := strings.TrimSpace(p.Prompt)

	surface := strings.TrimSpace(p.Surface)
	if !p.NoLaunch {
		trySurface := surface
		if trySurface == "" {
			trySurface = "chat"
		}
		launchRes, lErr := svc.Orca.AgentLaunch(ctx, orcacli.LaunchOptions{
			Agent:        normAgent,
			WorktreePath: wtPath,
			Prompt:       launchPrompt,
			Model:        resolvedModel,
			Effort:       resolvedEffort,
			Surface:      trySurface,
			Focus:        p.Focus,
		})
		if lErr != nil && surface == "" {
			launchRes, lErr = svc.Orca.AgentLaunch(ctx, orcacli.LaunchOptions{
				Agent:        normAgent,
				WorktreePath: wtPath,
				Prompt:       launchPrompt,
				Model:        resolvedModel,
				Effort:       resolvedEffort,
				Surface:      "",
				Focus:        p.Focus,
			})
		} else if lErr == nil {
			surface = trySurface
		}
		if lErr != nil {
			return nil, lErr
		}
		sessionID = launchRes.OrcaSessionID
		handle = launchRes.Handle
		if launchPrompt != "" {
			state = "working"
			turnStartedAt = now
		}
		var wg sync.WaitGroup
		if sessionID != "" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = svc.Orca.ChatRename(ctx, sessionID, displayTitle)
			}()
		} else if strings.HasPrefix(handle, "term_") {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = svc.Orca.TerminalRename(ctx, handle, displayTitle)
			}()
		}
		if wtPath != "" {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = svc.Orca.WorktreeSet(ctx, wtPath, displayTitle, "")
			}()
		}
		wg.Wait()
	}

	rec := &store.ThreadRecord{
		ID:            threadID,
		Project:       proj.Name,
		URI:           threadURI,
		Title:         strings.TrimSpace(p.Title),
		StatusPrefix:  strings.TrimSpace(p.StatusPrefix),
		DisplayTitle:  displayTitle,
		Goal:          strings.TrimSpace(p.Goal),
		Agent:         normAgent,
		Model:         resolvedModel,
		Effort:        resolvedEffort,
		Surface:       surface,
		Repo:          repoName,
		Branch:        branchName,
		WorktreeName:  wtName,
		WorktreePath:  wtPath,
		BindingPath:   bindPath,
		OrcaSessionID: sessionID,
		OrcaHandle:    handle,
		State:         state,
		Checklist:     p.Checklist,
		TurnStartedAt: turnStartedAt,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := svc.Store.WithLock(func() error {
		return svc.Store.SaveThreadUnlocked(rec)
	}); err != nil {
		return nil, err
	}
	return rec, nil
}

func (svc *Service) ThreadList(ctx context.Context, project string, includeClosed, refreshLive bool) ([]store.ThreadRecord, error) {
	var liveBySession map[string]orcacli.LiveAgent
	if refreshLive {
		if live, err := svc.Orca.AgentList(ctx, "", ""); err == nil {
			liveBySession = make(map[string]orcacli.LiveAgent, len(live))
			for _, a := range live {
				if a.OrcaSessionID != "" {
					liveBySession[a.OrcaSessionID] = a
				}
			}
		}
	}
	var out []store.ThreadRecord
	err := svc.Store.WithLock(func() error {
		list, e := svc.Store.ListThreadsUnlocked(project, includeClosed)
		if e != nil {
			return e
		}
		now := svc.nowRFC3339()
		for i := range list {
			if liveBySession != nil && list[i].State != "closed" && list[i].OrcaSessionID != "" {
				if live, ok := liveBySession[list[i].OrcaSessionID]; ok {
					changed := applyLiveState(&list[i], live, now)
					if changed {
						_ = svc.Store.SaveThreadUnlocked(&list[i])
					}
				}
			}
		}
		out = list
		return nil
	})
	return out, err
}

func applyLiveState(rec *store.ThreadRecord, live orcacli.LiveAgent, now string) bool {
	changed := false
	if live.State != "" && rec.State != "closed" && rec.State != live.State {
		if live.State == "working" {
			rec.LastNotifiedState = ""
			rec.TurnStartedAt = now
		}
		rec.State = live.State
		changed = true
	}
	if live.LastAssistantMessage != "" && rec.LastAssistantMessage != live.LastAssistantMessage {
		rec.LastAssistantMessage = live.LastAssistantMessage
		changed = true
	}
	if changed {
		rec.LastObservedAt = now
		rec.UpdatedAt = now
	}
	return changed
}

func (svc *Service) ThreadRead(ctx context.Context, projectHint, threadOrURI string, limit int, refreshLive bool) (*ReadThreadResponse, error) {
	proj, id, err := store.ResolveThreadRef(projectHint, threadOrURI)
	if err != nil {
		return nil, err
	}
	var rec *store.ThreadRecord
	if err := svc.Store.WithLock(func() error {
		t, e := svc.Store.GetThreadUnlocked(proj, id)
		rec = t
		return e
	}); err != nil {
		return nil, err
	}
	resp := &ReadThreadResponse{Thread: *rec}
	if refreshLive && rec.OrcaSessionID != "" {
		if live, sErr := svc.Orca.AgentShow(ctx, rec.OrcaSessionID); sErr == nil && live != nil {
			resp.Live = live
			now := svc.nowRFC3339()
			_ = svc.Store.WithLock(func() error {
				latest, gErr := svc.Store.GetThreadUnlocked(proj, id)
				if gErr != nil {
					return nil
				}
				if applyLiveState(latest, *live, now) {
					_ = svc.Store.SaveThreadUnlocked(latest)
				}
				resp.Thread = *latest
				return nil
			})
		}
		if readRes, rErr := svc.Orca.AgentRead(ctx, rec.OrcaSessionID, limit); rErr == nil {
			resp.Read = &readRes
		}
	}
	return resp, nil
}

func resolveThreadMailTarget(rec *store.ThreadRecord) (string, error) {
	if rec.OrcaSessionID != "" {
		return orcacli.FormatSessionTarget(rec.OrcaSessionID), nil
	}
	if rec.OrcaHandle != "" {
		return rec.OrcaHandle, nil
	}
	return "", fmt.Errorf("thread %s has no active Orca session ID or handle", rec.ID)
}

func (svc *Service) ThreadMessage(ctx context.Context, p MessageThreadParams) (*orcacli.MailResult, *store.ThreadRecord, error) {
	if strings.TrimSpace(p.Message) == "" {
		return nil, nil, errors.New("message text is required")
	}
	var rec *store.ThreadRecord
	var proj, id string
	var err error
	if p.ToCoordinator && strings.TrimSpace(p.Thread) == "" {
		proj, err = store.ValidateProjectSlug(p.Project)
		if err != nil {
			return nil, nil, err
		}
	} else {
		proj, id, err = store.ResolveThreadRef(p.Project, p.Thread)
		if err != nil {
			return nil, nil, err
		}

		if err := svc.Store.WithLock(func() error {
			t, e := svc.Store.GetThreadUnlocked(proj, id)
			rec = t
			return e
		}); err != nil {
			return nil, nil, err
		}
	}
	if !p.ToCoordinator && rec.State == "closed" {
		return nil, nil, fmt.Errorf("thread %s is closed", rec.URI)
	}
	var to string
	if p.ToCoordinator {
		projRec, pErr := svc.Store.GetProject(proj)
		if pErr != nil {
			return nil, nil, pErr
		}
		if strings.TrimSpace(projRec.BotName) == "" {
			return nil, nil, fmt.Errorf("project %q has no coordinator bot_name configured", proj)
		}
		to = "bot:" + strings.TrimSpace(projRec.BotName)
	} else {
		if os.Getenv("ORCA_TERMINAL_HANDLE") == "" && (rec.OrcaSessionID == "" || rec.Surface == "terminal" || strings.HasPrefix(rec.OrcaHandle, "term_")) {
			return nil, nil, errors.New("external message requires a Chat session")
		}
		to, err = resolveThreadMailTarget(rec)
		if err != nil {
			return nil, nil, err
		}
	}
	subject := strings.TrimSpace(p.Subject)
	if subject == "" {
		if p.ToCoordinator {
			subject = "[" + proj + "] 連絡"
			if rec != nil {
				subject = fmt.Sprintf("[%s] スレッド連絡: %s", proj, rec.DisplayTitle)
			}
		} else {
			subject = rec.DisplayTitle
		}
	}
	mailType := strings.TrimSpace(p.Type)
	if mailType == "" {
		mailType = "handoff"
	}
	body := p.Message
	if p.ToCoordinator && rec != nil && !strings.Contains(body, rec.URI) {
		body = fmt.Sprintf("送信元スレッド: %s (%s)\n\n%s", rec.DisplayTitle, rec.URI, body)
	}
	var res orcacli.MailResult
	if !p.ToCoordinator && rec.OrcaSessionID != "" && !strings.HasPrefix(rec.OrcaHandle, "term_") {
		res, err = svc.Orca.AgentSend(ctx, rec.OrcaSessionID, body)
	} else {
		res, err = svc.Orca.SendMail(ctx, orcacli.MailOptions{
			To:      to,
			Subject: subject,
			Body:    body,
			Type:    mailType,
		})
	}
	if err != nil {
		return nil, nil, err
	}
	if !p.ToCoordinator {
		now := svc.nowRFC3339()
		_ = svc.Store.WithLock(func() error {
			latest, gErr := svc.Store.GetThreadUnlocked(proj, id)
			if gErr != nil {
				return gErr
			}
			latest.State = "working"
			latest.LastNotifiedState = ""
			latest.TurnStartedAt = now
			latest.UpdatedAt = now
			if sErr := svc.Store.SaveThreadUnlocked(latest); sErr != nil {
				return sErr
			}
			rec = latest
			return nil
		})
	}
	return &res, rec, nil
}

func (svc *Service) ThreadRename(ctx context.Context, p RenameThreadParams) (*store.ThreadRecord, error) {
	proj, id, err := store.ResolveThreadRef(p.Project, p.Thread)
	if err != nil {
		return nil, err
	}
	var updated *store.ThreadRecord
	err = svc.Store.WithLock(func() error {
		rec, gErr := svc.Store.GetThreadUnlocked(proj, id)
		if gErr != nil {
			return gErr
		}
		if strings.TrimSpace(p.Title) != "" {
			rec.Title = strings.TrimSpace(p.Title)
		}
		if p.HasStatusPrefix {
			rec.StatusPrefix = strings.TrimSpace(p.StatusPrefix)
		}
		rec.UpdatedAt = svc.nowRFC3339()
		if err := svc.Store.SaveThreadUnlocked(rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	if updated.OrcaSessionID != "" {
		_ = svc.Orca.ChatRename(ctx, updated.OrcaSessionID, updated.DisplayTitle)
	} else if strings.HasPrefix(updated.OrcaHandle, "term_") {
		_ = svc.Orca.TerminalRename(ctx, updated.OrcaHandle, updated.DisplayTitle)
	}
	if updated.WorktreePath != "" {
		_ = svc.Orca.WorktreeSet(ctx, updated.WorktreePath, updated.DisplayTitle, "")
	}
	return updated, nil
}

func (svc *Service) ThreadChecklist(p ChecklistThreadParams) (*store.ThreadRecord, error) {
	proj, id, err := store.ResolveThreadRef(p.Project, p.Thread)
	if err != nil {
		return nil, err
	}
	for _, item := range p.Checklist {
		switch item.Status {
		case "pending", "in_progress", "done", "skipped", "failed":
		default:
			return nil, fmt.Errorf("invalid checklist status %q for item %q", item.Status, item.Title)
		}
	}
	var updated *store.ThreadRecord
	err = svc.Store.WithLock(func() error {
		rec, gErr := svc.Store.GetThreadUnlocked(proj, id)
		if gErr != nil {
			return gErr
		}
		if p.HasGoal {
			rec.Goal = strings.TrimSpace(p.Goal)
		}
		if p.Checklist != nil {
			rec.Checklist = p.Checklist
		}
		rec.UpdatedAt = svc.nowRFC3339()
		if err := svc.Store.SaveThreadUnlocked(rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	return updated, err
}

func (svc *Service) ThreadCurrent(p CurrentThreadParams) (*CurrentThreadResponse, error) {
	rawCWD := strings.TrimSpace(p.CWD)
	if rawCWD == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		rawCWD = wd
	}
	canonCWD, err := binding.CanonicalPath(rawCWD)
	if err != nil {
		return nil, err
	}
	wb, _ := binding.Lookup(svc.Store.Root, canonCWD)

	var matchedThread *store.ThreadRecord
	var matchedProj *store.ProjectRecord
	err = svc.Store.WithLock(func() error {
		all, lErr := svc.Store.ListThreadsUnlocked("", true)
		if lErr != nil {
			return lErr
		}
		bestLen := -1
		for i := range all {
			th := &all[i]
			if strings.TrimSpace(th.WorktreePath) == "" {
				continue
			}
			canonWT, cErr := binding.CanonicalPath(th.WorktreePath)
			if cErr != nil {
				continue
			}
			if canonCWD == canonWT || strings.HasPrefix(canonCWD, canonWT+string(filepath.Separator)) {
				score := len(canonWT) * 2
				if th.State != "closed" {
					score++
				}
				if score > bestLen {
					bestLen = score
					copyRec := *th
					matchedThread = &copyRec
				}
			}
		}
		projName := ""
		if matchedThread != nil {
			projName = matchedThread.Project
		} else if wb != nil && wb.Project != "" {
			projName = wb.Project
		}
		if projName != "" {
			if pr, pErr := svc.Store.GetProjectUnlocked(projName); pErr == nil {
				matchedProj = pr
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if matchedThread == nil && (wb == nil || wb.Project == "") {
		return nil, fmt.Errorf("no Orca project or thread bound to %q", rawCWD)
	}

	resp := &CurrentThreadResponse{}
	if matchedProj != nil {
		resp.Project = matchedProj.Name
		resp.ProjectURI = matchedProj.URI
		resp.ProjectTitle = matchedProj.Title
		resp.InstructionsPath = matchedProj.InstructionsPath
		resp.SkillsRoot = matchedProj.SkillsRoot
	}
	if wb != nil {
		if resp.Project == "" && wb.Project != "" {
			resp.Project = wb.Project
			resp.ProjectURI = store.ProjectURI(wb.Project)
		}
		if wb.InstructionsPath != "" {
			resp.InstructionsPath = wb.InstructionsPath
		}
		if wb.SkillsRoot != "" {
			resp.SkillsRoot = wb.SkillsRoot
		}
	}
	if matchedThread != nil {
		if resp.Project == "" {
			resp.Project = matchedThread.Project
			resp.ProjectURI = store.ProjectURI(matchedThread.Project)
		}
		resp.ThreadURI = matchedThread.URI
		resp.Thread = matchedThread
		instBundle := svc.Store.ThreadInstanceBundleFile(matchedThread.Project, matchedThread.ID)
		if st, sErr := os.Stat(instBundle); sErr == nil && st.Mode().IsRegular() {
			resp.InstructionsPath = instBundle
		}
	}
	if p.IncludeInstructions && resp.InstructionsPath != "" {
		if raw, rErr := os.ReadFile(resp.InstructionsPath); rErr == nil {
			resp.Instructions = string(raw)
		}
	}
	return resp, nil
}

func checkWorktreeChanges(ctx context.Context, wtPath string) error {
	if _, err := os.Lstat(filepath.Join(wtPath, ".git")); err != nil {
		return err
	}
	status, err := gitOutput(ctx, wtPath, true, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none", "--no-renames", "-z")
	if err != nil {
		return err
	}
	if status != "" {
		const limit = 5
		changes := strings.SplitN(strings.TrimSuffix(status, "\x00"), "\x00", limit+1)
		return fmt.Errorf("worktree %s has uncommitted changes or untracked files: %q; commit and push first or pass force=true to discard", wtPath, changes[:min(len(changes), limit)])
	}
	return nil
}

func checkUnpushedCommits(ctx context.Context, wtPath string) error {
	countStr, err := gitOutput(ctx, wtPath, true, "rev-list", "--count", "HEAD", "--not", "--remotes")
	if err != nil {
		return err
	}
	if countStr != "0" {
		return fmt.Errorf("worktree %s has unpushed local commits; push the branch first or pass force=true to discard", wtPath)
	}
	return nil
}

func recheckWorktreeRemoval(ctx context.Context, wtPath string) error {
	if err := checkUnpushedCommits(ctx, wtPath); err != nil {
		return err
	}
	return checkWorktreeChanges(ctx, wtPath)
}

func isPathInsideWorktree(callerCWD, wtPath string) bool {
	if strings.TrimSpace(callerCWD) == "" || strings.TrimSpace(wtPath) == "" {
		return false
	}
	canonCaller, err1 := binding.CanonicalPath(callerCWD)
	canonWT, err2 := binding.CanonicalPath(wtPath)
	if err1 != nil || err2 != nil || canonCaller == "" || canonWT == "" {
		return false
	}
	return canonCaller == canonWT || strings.HasPrefix(canonCaller, canonWT+string(filepath.Separator))
}

func spawnDetachedCompleteClose(storeRoot, project, threadID string, delayMS int) error {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return errors.New("cannot resolve current executable for detached close")
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devNull.Close()

	cmd := exec.Command(exe, "thread", "complete-close", "--project", project, "--thread", threadID, "--delay-ms", fmt.Sprint(delayMS))
	env := os.Environ()
	if strings.TrimSpace(storeRoot) != "" {
		env = append(env, "ORCA_PROJECTS_DIR="+storeRoot)
	}
	cmd.Env = env
	if home := binding.HomeDir(); home != "" {
		cmd.Dir = home
	} else {
		cmd.Dir = os.TempDir()
	}
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func (svc *Service) CompletePendingClose(ctx context.Context, projectHint, threadOrURI string) (*store.ThreadRecord, error) {
	proj, id, err := store.ResolveThreadRef(projectHint, threadOrURI)
	if err != nil {
		return nil, err
	}
	var rec *store.ThreadRecord
	if err := svc.Store.WithLock(func() error {
		t, gErr := svc.Store.GetThreadUnlocked(proj, id)
		rec = t
		return gErr
	}); err != nil {
		return nil, err
	}
	wtPath := strings.TrimSpace(rec.WorktreePath)
	if !rec.PendingWorktreeRemove || rec.State != "closed" {
		return rec, errors.New("no pending close")
	}
	if wtPath == "" {
		return svc.saveRemovalResult(rec, nil)
	}
	if _, err := os.Stat(wtPath); errors.Is(err, os.ErrNotExist) {
		return svc.saveRemovalResult(rec, nil)
	} else if err != nil {
		return nil, err
	}
	if !rec.ForceRemove {
		if err := recheckWorktreeRemoval(ctx, wtPath); err != nil {
			return nil, err
		}
	}
	return svc.removeClosedWorktree(ctx, rec)
}

func (svc *Service) removeClosedWorktree(ctx context.Context, rec *store.ThreadRecord) (*store.ThreadRecord, error) {
	wtPath := strings.TrimSpace(rec.WorktreePath)
	rmErr := svc.Orca.WorktreeRemove(ctx, wtPath, rec.ForceRemove, true)
	if rmErr != nil {
		if _, afterStat := os.Stat(wtPath); errors.Is(afterStat, os.ErrNotExist) {
			rmErr = nil
		}
	}
	return svc.saveRemovalResult(rec, rmErr)
}

func (svc *Service) saveRemovalResult(rec *store.ThreadRecord, rmErr error) (*store.ThreadRecord, error) {
	var updated *store.ThreadRecord
	saveErr := svc.Store.WithLock(func() error {
		latest, gErr := svc.Store.GetThreadUnlocked(rec.Project, rec.ID)
		if gErr != nil {
			return gErr
		}
		if rmErr == nil {
			latest.PendingWorktreeRemove = false
			latest.WorktreeRemoved = true
			latest.LastCloseError = ""
		} else {
			latest.PendingWorktreeRemove = true
			latest.LastCloseError = rmErr.Error()
		}
		latest.UpdatedAt = svc.nowRFC3339()
		if sErr := svc.Store.SaveThreadUnlocked(latest); sErr != nil {
			return sErr
		}
		updated = latest
		return nil
	})
	if rmErr != nil {
		return updated, rmErr
	}
	return updated, saveErr
}

func (svc *Service) ThreadClose(p CloseThreadParams) (*store.ThreadRecord, error) {
	proj, id, err := store.ResolveThreadRef(p.Project, p.Thread)
	if err != nil {
		return nil, err
	}
	unbind := !p.KeepBinding
	removeWT := !p.KeepWorktree

	var existing *store.ThreadRecord
	if err := svc.Store.WithLock(func() error {
		t, gErr := svc.Store.GetThreadUnlocked(proj, id)
		existing = t
		return gErr
	}); err != nil {
		return nil, err
	}

	bg := context.Background()
	wtPath := strings.TrimSpace(existing.WorktreePath)
	if removeWT && wtPath != "" && !p.Force {
		if err := checkWorktreeChanges(bg, wtPath); err != nil {
			return nil, err
		}
		if err := checkUnpushedCommits(bg, wtPath); err != nil {
			return nil, err
		}
	}

	callerCWD := strings.TrimSpace(p.CallerCWD)
	if callerCWD == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			callerCWD = wd
		}
	}
	selfClosing := removeWT && wtPath != "" && !p.SkipAsyncSelfClose && isPathInsideWorktree(callerCWD, wtPath)

	now := svc.nowRFC3339()
	var updated *store.ThreadRecord
	err = svc.Store.WithLock(func() error {
		rec, gErr := svc.Store.GetThreadUnlocked(proj, id)
		if gErr != nil {
			return gErr
		}
		if removeWT && rec.WorktreePath != "" && !rec.WorktreeRemoved && !p.Force {
			if err := recheckWorktreeRemoval(bg, rec.WorktreePath); err != nil {
				return err
			}
		}
		rec.State = "closed"
		if rec.ClosedAt == "" {
			rec.ClosedAt = now
		}
		rec.UpdatedAt = now
		if unbind && rec.WorktreePath != "" {
			_ = binding.Remove(svc.Store.Root, rec.WorktreePath)
			_ = os.Remove(svc.Store.ThreadInstanceBundleFile(proj, id))
			rec.BindingPath = ""
		}
		if removeWT && rec.WorktreePath != "" && !rec.WorktreeRemoved {
			rec.PendingWorktreeRemove = true
			rec.ForceRemove = p.Force
		}
		if err := svc.Store.SaveThreadUnlocked(rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if err != nil || updated == nil || wtPath == "" {
		return updated, err
	}

	if removeWT {
		if selfClosing {
			_ = spawnDetachedCompleteClose(svc.Store.Root, proj, id, 1500)
			return updated, nil
		}
		if updated.PendingWorktreeRemove {
			return svc.removeClosedWorktree(bg, updated)
		}
		return updated, nil
	}
	_ = svc.Orca.WorktreeSet(bg, wtPath, "", "completed")
	return updated, nil
}

func (svc *Service) ScheduleWakeup(p ScheduleWakeupParams) (*store.WakeupRecord, error) {
	wakeTime, err := time.Parse(time.RFC3339, strings.TrimSpace(p.WakeAt))
	if err != nil {
		return nil, fmt.Errorf("invalid wake_at %q (expected RFC3339 timestamp): %w", p.WakeAt, err)
	}
	if strings.TrimSpace(p.Message) == "" {
		return nil, errors.New("wakeup message is required")
	}
	targetKind := strings.TrimSpace(p.TargetKind)
	if targetKind == "" {
		if strings.TrimSpace(p.Thread) != "" {
			targetKind = "thread"
		} else {
			targetKind = "coordinator"
		}
	}
	if targetKind != "coordinator" && targetKind != "thread" {
		return nil, fmt.Errorf("invalid target_kind %q (must be coordinator or thread)", targetKind)
	}

	var projSlug, threadID string
	if targetKind == "thread" {
		projSlug, threadID, err = store.ResolveThreadRef(p.Project, p.Thread)
		if err != nil {
			return nil, err
		}
	} else {
		projSlug, err = store.ValidateProjectSlug(p.Project)
		if err != nil {
			return nil, err
		}
	}

	id, err := store.NewID("wk")
	if err != nil {
		return nil, err
	}
	now := svc.nowRFC3339()
	var created *store.WakeupRecord
	err = svc.Store.WithLock(func() error {
		proj, gErr := svc.Store.GetProjectUnlocked(projSlug)
		if gErr != nil {
			return gErr
		}
		if targetKind == "thread" {
			if _, tErr := svc.Store.GetThreadUnlocked(projSlug, threadID); tErr != nil {
				return tErr
			}
		}
		botName := strings.TrimSpace(p.BotName)
		if botName == "" {
			botName = proj.BotName
		}
		if targetKind == "coordinator" && botName == "" {
			return fmt.Errorf("project %q has no bot_name configured and bot_name was not specified", projSlug)
		}
		subject := strings.TrimSpace(p.Subject)
		if subject == "" {
			subject = fmt.Sprintf("[%s] scheduled wakeup", projSlug)
		}
		w := &store.WakeupRecord{
			ID:         id,
			Project:    projSlug,
			TargetKind: targetKind,
			ThreadID:   threadID,
			BotName:    botName,
			BotChatID:  strings.TrimSpace(p.BotChatID),
			WakeAt:     wakeTime.UTC().Format(time.RFC3339),
			Subject:    subject,
			Message:    p.Message,
			Status:     "pending",
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		if err := svc.Store.SaveWakeupUnlocked(w); err != nil {
			return err
		}
		created = w
		return nil
	})
	return created, err
}

func (svc *Service) ListWakeups(project, status string) ([]store.WakeupRecord, error) {
	var out []store.WakeupRecord
	err := svc.Store.WithLock(func() error {
		list, e := svc.Store.ListWakeupsUnlocked(project, strings.TrimSpace(status))
		out = list
		return e
	})
	return out, err
}

func (svc *Service) CancelWakeup(id string) (*store.WakeupRecord, error) {
	var updated *store.WakeupRecord
	err := svc.Store.WithLock(func() error {
		w, e := svc.Store.GetWakeupUnlocked(strings.TrimSpace(id))
		if e != nil {
			return e
		}
		if w.Status == "pending" {
			w.Status = "cancelled"
			w.UpdatedAt = svc.nowRFC3339()
			if err := svc.Store.SaveWakeupUnlocked(w); err != nil {
				return err
			}
		}
		updated = w
		return nil
	})
	return updated, err
}

// RunDaemonTick processes due wakeups and polls active threads for turn completions (including >600s long runs).
func (svc *Service) RunDaemonTick(ctx context.Context, opts TickOptions) (TickReport, error) {
	var report TickReport
	err := svc.Store.WithTickLock(func() error {
		var err error
		report, err = svc.runDaemonTick(ctx, opts)
		return err
	})
	return report, err
}

func (svc *Service) runDaemonTick(ctx context.Context, opts TickOptions) (TickReport, error) {
	threshold := opts.LongTurnThreshold
	if threshold <= 0 {
		threshold = 600 * time.Second
	}
	nowTime := svc.Now().UTC()
	nowStr := nowTime.Format(time.RFC3339)
	var report TickReport

	// 0. Complete any deferred worktree removals for closed threads.
	var pendingClose []store.ThreadRecord
	_ = svc.Store.WithLock(func() error {
		all, lErr := svc.Store.ListThreadsUnlocked("", true)
		if lErr != nil {
			return lErr
		}
		for _, th := range all {
			if th.State == "closed" && th.PendingWorktreeRemove && !th.WorktreeRemoved {
				pendingClose = append(pendingClose, th)
			}
		}
		return nil
	})
	for _, th := range pendingClose {
		_, _ = svc.CompletePendingClose(ctx, th.Project, th.ID)
	}

	// 1. Fire due wakeups.
	var due []store.WakeupRecord
	if err := svc.Store.WithLock(func() error {
		pending, e := svc.Store.ListWakeupsUnlocked("", "pending")
		if e != nil {
			return e
		}
		for _, w := range pending {
			wt, pErr := time.Parse(time.RFC3339, w.WakeAt)
			if pErr == nil && !wt.After(nowTime) {
				due = append(due, w)
			}
		}
		return nil
	}); err != nil {
		return report, err
	}

	for _, w := range due {
		var to, chat string
		var targetErr error
		if w.TargetKind == "coordinator" {
			to = "bot:" + w.BotName
			chat = w.BotChatID
		} else {
			_ = svc.Store.WithLock(func() error {
				th, tErr := svc.Store.GetThreadUnlocked(w.Project, w.ThreadID)
				if tErr != nil {
					targetErr = tErr
					return nil
				}
				to, targetErr = resolveThreadMailTarget(th)
				return nil
			})
		}
		var sendErr error
		if targetErr != nil {
			sendErr = targetErr
		} else if w.TargetKind == "thread" && strings.HasPrefix(to, "orca_session_id:") {
			_, sendErr = svc.Orca.AgentSend(ctx, to, w.Message)
		} else {
			_, sendErr = svc.Orca.SendMail(ctx, orcacli.MailOptions{
				To:      to,
				Chat:    chat,
				Subject: w.Subject,
				Body:    w.Message,
				Type:    "handoff",
			})
		}
		_ = svc.Store.WithLock(func() error {
			latest, gErr := svc.Store.GetWakeupUnlocked(w.ID)
			if gErr != nil || latest.Status != "pending" {
				return nil
			}
			ev := store.WatchEvent{
				Timestamp: nowStr,
				Project:   latest.Project,
				WakeupID:  latest.ID,
				ThreadID:  latest.ThreadID,
			}
			if sendErr != nil {
				latest.Status = "failed"
				latest.LastError = sendErr.Error()
				latest.UpdatedAt = nowStr
				ev.Kind = "wakeup_failed"
				ev.Summary = sendErr.Error()
			} else {
				latest.Status = "fired"
				latest.FiredAt = nowStr
				latest.UpdatedAt = nowStr
				report.FiredWakeups++
				ev.Kind = "wakeup_fired"
				ev.Summary = latest.Subject
			}
			_ = svc.Store.SaveWakeupUnlocked(latest)
			_ = svc.Store.AppendEventUnlocked(ev)
			report.Events = append(report.Events, ev)
			return nil
		})
	}

	// 2. Poll active threads and notify coordinator on turn completion / blocked transitions.
	var active []store.ThreadRecord
	var projectsByName map[string]store.ProjectRecord
	if err := svc.Store.WithLock(func() error {
		list, e := svc.Store.ListThreadsUnlocked("", false)
		if e != nil {
			return e
		}
		active = list
		projectsByName = map[string]store.ProjectRecord{}
		for _, th := range list {
			if _, ok := projectsByName[th.Project]; !ok {
				if p, pErr := svc.Store.GetProjectUnlocked(th.Project); pErr == nil && p != nil {
					projectsByName[th.Project] = *p
				}
			}
		}
		return nil
	}); err != nil {
		return report, err
	}

	if len(active) == 0 {
		return report, nil
	}
	liveList, err := svc.Orca.AgentList(ctx, "", "")
	if err != nil {
		return report, nil
	}
	liveBySession := make(map[string]orcacli.LiveAgent, len(liveList))
	for _, a := range liveList {
		if a.OrcaSessionID != "" {
			liveBySession[a.OrcaSessionID] = a
		}
	}

	for _, th := range active {
		if th.OrcaSessionID == "" {
			continue
		}
		live, ok := liveBySession[th.OrcaSessionID]
		if !ok || live.State == "" {
			continue
		}
		report.CheckedThreads++
		prevState := th.State
		pending := (th.TurnStartedAt != "" || prevState == "working" || live.State == "blocked") && th.LastNotifiedState != live.State
		if live.State == prevState && (live.State == "working" || !pending) {
			continue
		}

		if live.State == "working" {
			_ = svc.Store.WithLock(func() error {
				latest, gErr := svc.Store.GetThreadUnlocked(th.Project, th.ID)
				if gErr != nil {
					return nil
				}
				if latest.State == "closed" || latest.TurnStartedAt != th.TurnStartedAt {
					return nil
				}
				latest.State = "working"
				latest.TurnStartedAt = nowStr
				latest.LastObservedAt = nowStr
				latest.LastNotifiedState = ""
				latest.UpdatedAt = nowStr
				return svc.Store.SaveThreadUnlocked(latest)
			})
			continue
		}

		// Transitioned to a settled or blocked state ("done", "waiting", "blocked").
		var duration time.Duration
		if th.TurnStartedAt != "" {
			if started, pErr := time.Parse(time.RFC3339, th.TurnStartedAt); pErr == nil && nowTime.After(started) {
				duration = nowTime.Sub(started)
			}
		}
		longTurn := duration >= threshold

		var notifiedBot string
		proj, hasProj := projectsByName[th.Project]
		if pending && hasProj && proj.BotName != "" {
			kindLabel := "ターン完了"
			if live.State == "blocked" {
				kindLabel = "確認待ち停止"
			}
			subject := fmt.Sprintf("[%s] %s: %s", th.Project, kindLabel, th.DisplayTitle)
			var body strings.Builder
			fmt.Fprintf(&body, "スレッド: %s\n件名: %s\nエージェント: %s\n状態: %s\n", th.URI, th.DisplayTitle, th.Agent, live.State)
			if duration > 0 {
				fmt.Fprintf(&body, "経過秒数: %d\n", int(duration.Seconds()))
			}
			if live.LastAssistantMessage != "" {
				fmt.Fprintf(&body, "\n直近の応答:\n%s\n", live.LastAssistantMessage)
			}
			if _, mErr := svc.Orca.SendMail(ctx, orcacli.MailOptions{
				To:      "bot:" + proj.BotName,
				Subject: subject,
				Body:    body.String(),
				Type:    "handoff",
			}); mErr == nil {
				notifiedBot = proj.BotName
			}
		}

		evKind := "thread_turn_completed"
		if live.State == "blocked" {
			evKind = "thread_blocked"
		}
		ev := store.WatchEvent{
			Timestamp:   nowStr,
			Project:     th.Project,
			Kind:        evKind,
			ThreadID:    th.ID,
			ThreadURI:   th.URI,
			State:       live.State,
			DurationSec: duration.Seconds(),
			LongTurn:    longTurn,
			NotifiedBot: notifiedBot,
			Summary:     th.DisplayTitle,
		}
		_ = svc.Store.WithLock(func() error {
			latest, gErr := svc.Store.GetThreadUnlocked(th.Project, th.ID)
			if gErr != nil {
				return nil
			}
			if latest.State == "closed" || latest.TurnStartedAt != th.TurnStartedAt {
				return nil
			}
			applyLiveState(latest, live, nowStr)
			if notifiedBot != "" {
				latest.LastNotifiedState = live.State
			}
			_ = svc.Store.SaveThreadUnlocked(latest)
			_ = svc.Store.AppendEventUnlocked(ev)
			report.Events = append(report.Events, ev)
			return nil
		})
	}
	return report, nil
}
