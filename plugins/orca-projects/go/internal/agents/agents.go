package agents

import (
	"fmt"
	"strings"
)

const (
	Claude      = "claude"
	Codex       = "codex"
	Antigravity = "antigravity"
	Pi          = "pi"
)

// Supported returns the canonical Orca agent identifiers supported for both coordinators and threads.
func Supported() []string {
	return []string{Claude, Codex, Antigravity, Pi}
}

// Normalize maps user or config aliases (including agy and gpt) to canonical Orca CLI agent IDs.
func Normalize(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "claude", "claude-code", "claudecode":
		return Claude, nil
	case "codex", "gpt", "openai-codex":
		return Codex, nil
	case "antigravity", "agy", "gemini":
		return Antigravity, nil
	case "pi":
		return Pi, nil
	case "":
		return "", fmt.Errorf("agent is empty (supported: claude, codex, antigravity/agy, pi)")
	default:
		return "", fmt.Errorf("unsupported agent %q (supported: claude, codex, antigravity/agy, pi)", raw)
	}
}
