package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/u-ichi/orca-projects/internal/binding"
)

var (
	ProjectSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	ThreadSlugPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,95}$`)
	threadURIPattern   = regexp.MustCompile(`^orca://project/([a-z0-9][a-z0-9_-]{0,62})/thread/([A-Za-z0-9][A-Za-z0-9_-]{0,95})$`)
	projectURIPattern  = regexp.MustCompile(`^orca://project/([a-z0-9][a-z0-9_-]{0,62})/?$`)
)

type MCPServerSpec struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

type AgentLaunchDefault struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

type ProjectRecord struct {
	Name                string                        `json:"name"`
	URI                 string                        `json:"uri"`
	Title               string                        `json:"title,omitempty"`
	ConfigRepo          string                        `json:"config_repo,omitempty"`
	ConfigProjectDir    string                        `json:"config_project_dir,omitempty"`
	ConfigRepoDir       string                        `json:"config_repo_dir,omitempty"`
	BotName             string                        `json:"bot_name,omitempty"`
	BotFolder           string                        `json:"bot_folder,omitempty"`
	CoordinatorAgent    string                        `json:"coordinator_agent"`
	DefaultThreadAgent  string                        `json:"default_thread_agent"`
	DefaultThreadModel  string                        `json:"default_thread_model,omitempty"`
	DefaultThreadEffort string                        `json:"default_thread_effort,omitempty"`
	AgentDefaults       map[string]AgentLaunchDefault `json:"agent_defaults,omitempty"`
	DefaultRepo         string                        `json:"default_repo,omitempty"`
	ProjectsRoot        string                        `json:"projects_root,omitempty"`
	InstructionsPath    string                        `json:"instructions_path"`
	SkillsRoot          string                        `json:"skills_root"`
	AppliedSHA          string                        `json:"applied_sha,omitempty"`
	MCPServers          []MCPServerSpec               `json:"mcp_servers,omitempty"`
	HourlyEnabled       *bool                         `json:"hourly_enabled,omitempty"`
	HourlyMinute        *int                          `json:"hourly_minute,omitempty"`
	HourlyAutomationID  string                        `json:"hourly_automation_id,omitempty"`
	CreatedAt           string                        `json:"created_at"`
	UpdatedAt           string                        `json:"updated_at"`
}

type ChecklistItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type ThreadRecord struct {
	ID                    string          `json:"id"`
	Project               string          `json:"project"`
	URI                   string          `json:"uri"`
	Title                 string          `json:"title"`
	StatusPrefix          string          `json:"status_prefix,omitempty"`
	DisplayTitle          string          `json:"display_title"`
	Goal                  string          `json:"goal,omitempty"`
	Agent                 string          `json:"agent"`
	Model                 string          `json:"model,omitempty"`
	Effort                string          `json:"effort,omitempty"`
	Surface               string          `json:"surface,omitempty"`
	Repo                  string          `json:"repo,omitempty"`
	Branch                string          `json:"branch,omitempty"`
	WorktreeName          string          `json:"worktree_name,omitempty"`
	WorktreePath          string          `json:"worktree_path"`
	BindingPath           string          `json:"binding_path,omitempty"`
	OrcaSessionID         string          `json:"orca_session_id,omitempty"`
	OrcaHandle            string          `json:"orca_handle,omitempty"`
	State                 string          `json:"state"`
	Checklist             []ChecklistItem `json:"checklist,omitempty"`
	TurnStartedAt         string          `json:"turn_started_at,omitempty"`
	LastObservedAt        string          `json:"last_observed_at,omitempty"`
	LastNotifiedState     string          `json:"last_notified_state,omitempty"`
	LastAssistantMessage  string          `json:"last_assistant_message,omitempty"`
	CreatedAt             string          `json:"created_at"`
	UpdatedAt             string          `json:"updated_at"`
	ClosedAt              string          `json:"closed_at,omitempty"`
	ForceRemove           bool            `json:"force_remove,omitempty"`
	PendingWorktreeRemove bool            `json:"pending_worktree_remove,omitempty"`
	WorktreeRemoved       bool            `json:"worktree_removed,omitempty"`
	LastCloseError        string          `json:"last_close_error,omitempty"`
}

type WakeupRecord struct {
	ID         string `json:"id"`
	Project    string `json:"project"`
	TargetKind string `json:"target_kind"` // "coordinator" or "thread"
	ThreadID   string `json:"thread_id,omitempty"`
	BotName    string `json:"bot_name,omitempty"`
	BotChatID  string `json:"bot_chat_id,omitempty"`
	WakeAt     string `json:"wake_at"`
	Subject    string `json:"subject"`
	Message    string `json:"message"`
	Status     string `json:"status"` // "pending", "fired", "cancelled", "failed"
	FiredAt    string `json:"fired_at,omitempty"`
	LastError  string `json:"last_error,omitempty"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type WatchEvent struct {
	Timestamp   string  `json:"timestamp"`
	Project     string  `json:"project"`
	Kind        string  `json:"kind"` // "thread_turn_completed", "thread_blocked", "wakeup_fired", "wakeup_failed", "hourly_reflected", "hourly_reflect_failed"
	ThreadID    string  `json:"thread_id,omitempty"`
	ThreadURI   string  `json:"thread_uri,omitempty"`
	WakeupID    string  `json:"wakeup_id,omitempty"`
	State       string  `json:"state,omitempty"`
	DurationSec float64 `json:"duration_sec,omitempty"`
	LongTurn    bool    `json:"long_turn,omitempty"`
	NotifiedBot string  `json:"notified_bot,omitempty"`
	Summary     string  `json:"summary,omitempty"`
}

type HourlyState struct {
	LastFailureHour  string `json:"last_failure_hour,omitempty"`
	LastCheckedAt    string `json:"last_checked_at,omitempty"`
	LastReflectedSHA string `json:"last_reflected_sha,omitempty"`
	LastReflectError string `json:"last_reflect_error,omitempty"`
	LastDailyDate    string `json:"last_daily_date,omitempty"`
	LastRunReason    string `json:"last_run_reason,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

func ProjectURI(project string) string {
	return "orca://project/" + project
}

func ThreadURI(project, threadID string) string {
	return "orca://project/" + project + "/thread/" + threadID
}

func ValidateProjectSlug(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if m := projectURIPattern.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	s = strings.TrimPrefix(s, "orca:")
	if !ProjectSlugPattern.MatchString(s) {
		return "", fmt.Errorf("invalid project name %q (must match %s)", raw, ProjectSlugPattern.String())
	}
	return s, nil
}

// ResolveThreadRef accepts either a bare thread ID (or "orca:<id>") alongside project, or a full orca://project/<p>/thread/<t> URI.
func ResolveThreadRef(projectHint, threadOrURI string) (project string, threadID string, err error) {
	trimmed := strings.TrimSpace(threadOrURI)
	if m := threadURIPattern.FindStringSubmatch(trimmed); m != nil {
		p, t := m[1], m[2]
		if strings.TrimSpace(projectHint) != "" {
			normHint, hErr := ValidateProjectSlug(projectHint)
			if hErr != nil {
				return "", "", hErr
			}
			if normHint != p {
				return "", "", fmt.Errorf("thread URI project %q does not match --project %q", p, normHint)
			}
		}
		return p, t, nil
	}
	p, pErr := ValidateProjectSlug(projectHint)
	if pErr != nil {
		return "", "", pErr
	}
	t := strings.TrimPrefix(trimmed, "orca:")
	if !ThreadSlugPattern.MatchString(t) {
		return "", "", fmt.Errorf("invalid thread ID %q", threadOrURI)
	}
	return p, t, nil
}

func NewID(prefix string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	ts := time.Now().UTC().Format("20060102_150405")
	return fmt.Sprintf("%s_%s_%s", prefix, ts, hex.EncodeToString(b[:])), nil
}

func ComposeDisplayTitle(prefix, title string) string {
	p := strings.TrimSpace(prefix)
	t := strings.TrimSpace(title)
	if p == "" {
		return t
	}
	if t == "" {
		return p
	}
	return p + " " + t
}

type Store struct {
	Root string
}

func Open(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		root = binding.OrcaProjectsRoot()
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	return &Store{Root: abs}, nil
}

func (s *Store) withLock(fn func() error) error {
	if err := os.MkdirAll(s.Root, 0700); err != nil {
		return err
	}
	return withFileLock(filepath.Join(s.Root, ".store.lock"), fn)
}

func (s *Store) WithHourlyLock(project string, fn func() error) error {
	slug, err := ValidateProjectSlug(project)
	if err != nil {
		return err
	}
	return withFileLock(filepath.Join(s.Root, ".hourly-"+slug+".lock"), fn)
}

func (s *Store) WithTickLock(fn func() error) error {
	return withFileLock(filepath.Join(s.Root, ".daemon-tick.lock"), fn)
}

func withFileLock(lockPath string, fn func() error) error {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func (s *Store) WithLock(fn func() error) error {
	return s.withLock(fn)
}

func (s *Store) ProjectDir(name string) string {
	return filepath.Join(s.Root, "projects", name)
}

func (s *Store) ProjectFile(name string) string {
	return filepath.Join(s.ProjectDir(name), "project.json")
}

func (s *Store) HourlyStateFile(name string) string {
	return filepath.Join(s.ProjectDir(name), "hourly-state.json")
}

func (s *Store) GetHourlyStateUnlocked(name string) (*HourlyState, error) {
	slug, err := ValidateProjectSlug(name)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.HourlyStateFile(slug))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &HourlyState{}, nil
		}
		return nil, err
	}
	var st HourlyState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *Store) SaveHourlyStateUnlocked(name string, st *HourlyState) error {
	slug, err := ValidateProjectSlug(name)
	if err != nil {
		return err
	}
	if st == nil {
		st = &HourlyState{}
	}
	return writeJSONAtomic(s.HourlyStateFile(slug), st)
}

func (s *Store) InstructionsDir(name string) string {
	return filepath.Join(s.ProjectDir(name), "instructions")
}

func (s *Store) InstructionsFile(name string) string {
	return filepath.Join(s.InstructionsDir(name), "current.md")
}

func (s *Store) CoordinatorBundleFile(name string) string {
	return filepath.Join(s.InstructionsDir(name), "coordinator.bundle.md")
}

func (s *Store) ThreadBundleFile(name string) string {
	return filepath.Join(s.InstructionsDir(name), "thread.bundle.md")
}

func (s *Store) ThreadInstanceBundleFile(project, threadID string) string {
	return filepath.Join(s.InstructionsDir(project), "threads", threadID+".bundle.md")
}

func (s *Store) SkillsDir(name string) string {
	return filepath.Join(s.ProjectDir(name), "skills")
}

func (s *Store) ThreadsDir(name string) string {
	return filepath.Join(s.ProjectDir(name), "threads")
}

func (s *Store) ThreadFile(project, threadID string) string {
	return filepath.Join(s.ThreadsDir(project), threadID+".json")
}

func (s *Store) WakeupsDir() string {
	return filepath.Join(s.Root, "wakeups")
}

func (s *Store) WakeupFile(id string) string {
	return filepath.Join(s.WakeupsDir(), id+".json")
}

func (s *Store) EventsFile(project string) string {
	return filepath.Join(s.Root, "events", project+".jsonl")
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteBytesAtomic(path, data, 0600)
}

func WriteBytesAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Store) SaveProjectUnlocked(p *ProjectRecord) error {
	if p == nil {
		return errors.New("nil project")
	}
	if _, err := ValidateProjectSlug(p.Name); err != nil {
		return err
	}
	p.URI = ProjectURI(p.Name)
	if err := os.MkdirAll(s.InstructionsDir(p.Name), 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(s.SkillsDir(p.Name), 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(s.ThreadsDir(p.Name), 0700); err != nil {
		return err
	}
	return writeJSONAtomic(s.ProjectFile(p.Name), p)
}

func (s *Store) GetProjectUnlocked(name string) (*ProjectRecord, error) {
	slug, err := ValidateProjectSlug(name)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.ProjectFile(slug))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("project %q not found", slug)
		}
		return nil, err
	}
	var p ProjectRecord
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) GetProject(name string) (*ProjectRecord, error) {
	var out *ProjectRecord
	err := s.withLock(func() error {
		p, e := s.GetProjectUnlocked(name)
		out = p
		return e
	})
	return out, err
}

func (s *Store) ListProjects() ([]ProjectRecord, error) {
	var list []ProjectRecord
	err := s.withLock(func() error {
		entries, e := os.ReadDir(filepath.Join(s.Root, "projects"))
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		if e != nil {
			return e
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			p, getErr := s.GetProjectUnlocked(entry.Name())
			if getErr == nil && p != nil {
				list = append(list, *p)
			}
		}
		slices.SortFunc(list, func(a, b ProjectRecord) int {
			return strings.Compare(a.Name, b.Name)
		})
		return nil
	})
	return list, err
}

func (s *Store) SaveThreadUnlocked(t *ThreadRecord) error {
	if t == nil {
		return errors.New("nil thread")
	}
	if _, err := ValidateProjectSlug(t.Project); err != nil {
		return err
	}
	if !ThreadSlugPattern.MatchString(t.ID) {
		return fmt.Errorf("invalid thread ID %q", t.ID)
	}
	t.URI = ThreadURI(t.Project, t.ID)
	t.DisplayTitle = ComposeDisplayTitle(t.StatusPrefix, t.Title)
	return writeJSONAtomic(s.ThreadFile(t.Project, t.ID), t)
}

func (s *Store) GetThreadUnlocked(project, threadID string) (*ThreadRecord, error) {
	p, id, err := ResolveThreadRef(project, threadID)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.ThreadFile(p, id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("thread %q in project %q not found", id, p)
		}
		return nil, err
	}
	var t ThreadRecord
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) ListThreadsUnlocked(project string, includeClosed bool) ([]ThreadRecord, error) {
	var projects []string
	if strings.TrimSpace(project) != "" {
		slug, err := ValidateProjectSlug(project)
		if err != nil {
			return nil, err
		}
		projects = []string{slug}
	} else {
		entries, err := os.ReadDir(filepath.Join(s.Root, "projects"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				projects = append(projects, entry.Name())
			}
		}
		slices.Sort(projects)
	}
	var out []ThreadRecord
	for _, p := range projects {
		entries, err := os.ReadDir(s.ThreadsDir(p))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			id := strings.TrimSuffix(entry.Name(), ".json")
			rec, getErr := s.GetThreadUnlocked(p, id)
			if getErr != nil || rec == nil {
				continue
			}
			if !includeClosed && rec.State == "closed" {
				continue
			}
			out = append(out, *rec)
		}
	}
	slices.SortFunc(out, func(a, b ThreadRecord) int {
		if a.UpdatedAt != b.UpdatedAt {
			return strings.Compare(b.UpdatedAt, a.UpdatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (s *Store) SaveWakeupUnlocked(w *WakeupRecord) error {
	if w == nil {
		return errors.New("nil wakeup")
	}
	if _, err := ValidateProjectSlug(w.Project); err != nil {
		return err
	}
	if !ThreadSlugPattern.MatchString(w.ID) {
		return fmt.Errorf("invalid wakeup ID %q", w.ID)
	}
	return writeJSONAtomic(s.WakeupFile(w.ID), w)
}

func (s *Store) GetWakeupUnlocked(id string) (*WakeupRecord, error) {
	if !ThreadSlugPattern.MatchString(id) {
		return nil, fmt.Errorf("invalid wakeup ID %q", id)
	}
	raw, err := os.ReadFile(s.WakeupFile(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("wakeup %q not found", id)
		}
		return nil, err
	}
	var w WakeupRecord
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

func (s *Store) ListWakeupsUnlocked(project, statusFilter string) ([]WakeupRecord, error) {
	var normProj string
	if strings.TrimSpace(project) != "" {
		var err error
		normProj, err = ValidateProjectSlug(project)
		if err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(s.WakeupsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []WakeupRecord
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		w, getErr := s.GetWakeupUnlocked(id)
		if getErr != nil || w == nil {
			continue
		}
		if normProj != "" && w.Project != normProj {
			continue
		}
		if statusFilter != "" && w.Status != statusFilter {
			continue
		}
		out = append(out, *w)
	}
	slices.SortFunc(out, func(a, b WakeupRecord) int {
		if a.WakeAt != b.WakeAt {
			return strings.Compare(a.WakeAt, b.WakeAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (s *Store) AppendEventUnlocked(ev WatchEvent) error {
	path := s.EventsFile(ev.Project)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(line)
	return err
}
