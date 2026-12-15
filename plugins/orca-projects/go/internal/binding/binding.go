package binding

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// WorktreeBinding matches plugins/projects-core2/go/internal/binding.WorktreeBinding byte-for-byte.
type WorktreeBinding struct {
	CWD              string `json:"cwd"`
	Project          string `json:"project,omitempty"`
	InstructionsPath string `json:"instructions_path"`
	SkillsRoot       string `json:"skills_root,omitempty"`
}

func HomeDir() string {
	if home, ok := os.LookupEnv("HOME"); ok && strings.TrimSpace(home) != "" {
		return strings.TrimSpace(home)
	}
	if u, err := user.LookupId(fmt.Sprint(os.Getuid())); err == nil {
		return u.HomeDir
	}
	return ""
}

func OrcaProjectsRoot() string {
	for _, key := range []string{"ORCA_PROJECTS_DIR", "ORCA_PROJECTS_HOME"} {
		if dir := strings.TrimSpace(os.Getenv(key)); dir != "" {
			if abs, err := filepath.Abs(dir); err == nil {
				return abs
			}
			return dir
		}
	}
	home := HomeDir()
	if home == "" {
		return filepath.Join(os.TempDir(), "orca-projects")
	}
	return filepath.Join(home, ".local", "share", "orca-projects")
}

func BindingsDirForRoot(root string) string {
	if dir := strings.TrimSpace(os.Getenv("PROJECTS_CORE2_BINDINGS_DIR")); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	if strings.TrimSpace(root) == "" {
		root = OrcaProjectsRoot()
	}
	return filepath.Join(root, "worktree-bindings")
}

func CanonicalPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty path")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	resolved, err := evalExistingPrefix(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func evalExistingPrefix(abs string) (string, error) {
	cleaned := filepath.Clean(abs)
	if target, err := filepath.EvalSymlinks(cleaned); err == nil {
		return target, nil
	}
	parent := filepath.Dir(cleaned)
	if parent == cleaned {
		return cleaned, nil
	}
	resolvedParent, err := evalExistingPrefix(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(cleaned)), nil
}

func BindingFileForCanonical(bindingsDir, canonicalCWD string) string {
	sum := sha256.Sum256([]byte(canonicalCWD))
	return filepath.Join(bindingsDir, hex.EncodeToString(sum[:])+".json")
}

func Save(root, cwd, instructionsPath, skillsRoot, project string) (string, error) {
	canonCWD, err := CanonicalPath(cwd)
	if err != nil {
		return "", fmt.Errorf("cwd: %w", err)
	}
	canonInst, err := CanonicalPath(instructionsPath)
	if err != nil {
		return "", fmt.Errorf("instructions: %w", err)
	}
	var canonSkills string
	if strings.TrimSpace(skillsRoot) != "" {
		canonSkills, err = CanonicalPath(skillsRoot)
		if err != nil {
			return "", fmt.Errorf("skills-root: %w", err)
		}
	}
	dir := BindingsDirForRoot(root)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	rec := WorktreeBinding{
		CWD:              canonCWD,
		Project:          strings.TrimSpace(project),
		InstructionsPath: canonInst,
		SkillsRoot:       canonSkills,
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	dest := BindingFileForCanonical(dir, canonCWD)
	tmp, err := os.CreateTemp(dir, ".bind-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return "", err
	}
	return dest, nil
}

func Remove(root, cwd string) error {
	canonCWD, err := CanonicalPath(cwd)
	if err != nil {
		return err
	}
	dest := BindingFileForCanonical(BindingsDirForRoot(root), canonCWD)
	if err := os.Remove(dest); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func Lookup(root, cwd string) (*WorktreeBinding, error) {
	if strings.TrimSpace(cwd) == "" {
		return nil, nil
	}
	cur, err := CanonicalPath(cwd)
	if err != nil {
		return nil, err
	}
	dir := BindingsDirForRoot(root)
	for {
		candidate := BindingFileForCanonical(dir, cur)
		data, readErr := os.ReadFile(candidate)
		if readErr == nil {
			var b WorktreeBinding
			if err := json.Unmarshal(data, &b); err == nil && b.InstructionsPath != "" {
				return &b, nil
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return nil, readErr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil, nil
}
