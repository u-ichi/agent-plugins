package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const prefix = "CONSUMER_AUTO_MODE_"
const judgePrompt = "rejudge"

type request struct {
	AgentID              string          `json:"agent_id"`
	AgentType            string          `json:"agent_type"`
	StopHookActive       bool            `json:"stop_hook_active"`
	LastAssistantMessage string          `json:"last_assistant_message"`
	Cwd                  string          `json:"cwd"`
	Session              string          `json:"session_id"`
	Reason               string          `json:"reason"`
	Mode                 string          `json:"permission_mode"`
	Transcript           string          `json:"transcript_path"`
	Tool                 string          `json:"tool_name"`
	ToolID               string          `json:"tool_use_id"`
	Input                json.RawMessage `json:"tool_input"`
}

type verdict struct {
	Decision string `json:"decision"`
	Rule     string `json:"rule"`
	Reason   string `json:"reason"`
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "hook" {
		hook(os.Args[2], os.Stdin, os.Stdout)
	}
}

func hook(event string, in io.Reader, out io.Writer) {
	var req request
	data, err := io.ReadAll(in)
	if err != nil || json.Unmarshal(data, &req) != nil || !filepath.IsLocal(req.Session) || filepath.Base(req.Session) != req.Session || req.Session == "." {
		return
	}
	dir := stateDir()
	if dir == "" {
		return
	}
	start := time.Now()
	pending := filepath.Join(dir, "pending", req.Session+".jsonl")
	approvals := filepath.Join(dir, "approvals", req.Session+".jsonl")
	switch event {
	case "subagent-start", "subagent-stop":
		if req.AgentType != judgeAgentType || req.AgentID == "" {
			return
		}
		if event == "subagent-start" {
			subagentStart(pending, req.AgentID, out)
		} else if req.Mode == "auto" {
			finishJudgment(dir, pending, approvals, "SubagentStop", start, req, req.LastAssistantMessage, out)
		}
		return
	}
	judgeRead := event == "pre-tool-use" && req.Tool == "Read" && req.AgentType == judgeAgentType
	if !judgeRead && (req.Mode != "auto" || req.Tool == "" || len(req.Input) == 0 || req.Input[0] != '{') {
		return
	}
	switch event {
	case "permission-denied":
		permissionDenied(dir, pending, start, req, out)
	case "pre-tool-use":
		if req.Tool == "SubagentHandback" && req.AgentType == judgeAgentType {
			var input struct {
				Message string `json:"message"`
			}
			json.Unmarshal(req.Input, &input)
			finishJudgment(dir, pending, approvals, "SubagentHandback", start, req, input.Message, out)
			return
		}
		if judgeRead {
			var input map[string]any
			if req.Mode == "auto" && json.Unmarshal(req.Input, &input) == nil && validJudgeReadInput(input, allowedPayloadFile(pending, req.AgentID)) {
				hookOutput(out, "PreToolUse", map[string]any{"permissionDecision": "allow"})
			} else {
				deny(out, "consumer-auto-mode: rejudge-denial may only Read its assigned trusted payload file.")
			}
			return
		}
		if req.Tool == "SendMessage" {
			var input struct {
				To string `json:"to"`
			}
			if json.Unmarshal(req.Input, &input) == nil && isUsedAgent(pending, input.To) {
				deny(out, "consumer-auto-mode: cannot resume a rejudge-denial subagent via SendMessage. Call the Agent tool to start a fresh rejudge-denial subagent if a denial is pending.")
				return
			}
		}
		if input := req.judgeInput(); input != nil {
			if !hasPending(pending, func(p pendingDenial) bool { return p.AgentID == "" }) {
				deny(out, "consumer-auto-mode: no pending auto mode denial to re-evaluate.")
				return
			}
			model := os.Getenv(prefix + "MODEL")
			if !validJudgeInput(input, model) {
				deny(out, judgeInstructions(model))
				return
			}
			hookOutput(out, "PreToolUse", map[string]any{"permissionDecision": "allow"})
			return
		}
		_, aErr := os.Stat(approvals)
		_, pErr := os.Stat(pending)
		if aErr != nil && pErr != nil {
			return
		}
		hash := req.hash()
		if hash == "" {
			return
		}
		if aErr == nil {
			if a, err := consume(approvals, req.Tool, hash); err == nil && a != nil {
				record(dir, "PreToolUse", start, req, verdict{Decision: "allow", Rule: a.Rule, Reason: "matched approval"}, 0, nil, nil)
				hookOutput(out, "PreToolUse", map[string]any{"permissionDecision": "allow", "permissionDecisionReason": "consumer-auto-mode: " + a.Rule})
				return
			}
		}
		if pErr == nil && hasPending(pending, func(p pendingDenial) bool { return p.AgentID == "" && p.Tool == req.Tool && p.Hash == hash }) {
			deny(out, judgeInstructions(os.Getenv(prefix+"MODEL")))
		}
	case "post-tool-use":
		if req.judgeInput() == nil {
			return
		}
		if a, err := latestApproval(approvals); err == nil && a != nil {
			hookOutput(out, "PostToolUse", map[string]any{"additionalContext": "consumer-auto-mode verified user autoMode rules (matched: " + a.Rule + ") and recorded a one-time PreToolUse approval for the denied " + a.Tool + " call. Retry the exact denied tool call now."})
		}
	}
}

func validJudgeReadInput(input map[string]any, allowed string) bool {
	for key := range input {
		if key != "file_path" && key != "offset" && key != "limit" {
			return false
		}
	}
	file, _ := input["file_path"].(string)
	if allowed == "" || !filepath.IsAbs(file) || filepath.Clean(file) != filepath.Clean(allowed) || slices.Contains(strings.Split(file, string(filepath.Separator)), "..") {
		return false
	}
	info, err := os.Lstat(allowed)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	actual, err := filepath.EvalSymlinks(file)
	expected, expectedErr := filepath.EvalSymlinks(allowed)
	return err == nil && expectedErr == nil && actual == expected
}

func validJudgeInput(input map[string]any, model string) bool {
	for key := range input {
		switch key {
		case "subagent_type", "description", "prompt", "run_in_background", "model":
		default:
			return false
		}
	}
	prompt, _ := input["prompt"].(string)
	if strings.TrimSpace(prompt) != judgePrompt {
		return false
	}
	if background, ok := input["run_in_background"]; ok && background != nil && background != false {
		return false
	}
	requestedModel, ok := input["model"]
	if model == "" {
		return !ok || requestedModel == nil || requestedModel == ""
	}
	return ok && requestedModel == model
}

func judgeInstructions(model string) string {
	const start = "This action was denied by auto mode and is pending consumer-auto-mode re-evaluation. Call the Agent tool synchronously (run_in_background: false) with only "
	const end = " now, then retry this exact tool call if approved."
	if model != "" {
		return start + fmt.Sprintf("subagent_type=%q, prompt=%q, model=%q, and description (no other arguments)", judgeAgentType, judgePrompt, model) + end
	}
	return start + fmt.Sprintf("subagent_type=%q, prompt=%q, and description (omit model and all other arguments)", judgeAgentType, judgePrompt) + end
}

func (req request) judgeInput() map[string]any {
	if req.Tool != "Agent" {
		return nil
	}
	var input map[string]any
	decoder := json.NewDecoder(bytes.NewReader(req.Input))
	decoder.UseNumber()
	if decoder.Decode(&input) != nil || input["subagent_type"] != judgeAgentType {
		return nil
	}
	return input
}

func hookOutput(out io.Writer, event string, fields map[string]any) {
	fields["hookEventName"] = event
	json.NewEncoder(out).Encode(map[string]any{"hookSpecificOutput": fields})
}

func deny(out io.Writer, reason string) {
	hookOutput(out, "PreToolUse", map[string]any{"permissionDecision": "deny", "permissionDecisionReason": reason})
}

func permissionDenied(dir, path string, start time.Time, req request, out io.Writer) {
	if os.Getenv("CLAUDE_CODE_REMOTE") != "true" && os.Getenv(prefix+"ALWAYS") != "1" {
		return
	}
	if req.Reason == "" || strings.HasPrefix(req.Reason, "Auto mode could not evaluate this action") || strings.Contains(req.Reason, "Classifier unavailable") {
		return
	}
	hash := req.hash()
	if hash == "" {
		return
	}
	rules, files := readAutoMode()
	if len(rules) == 0 {
		return
	}
	claude := os.Getenv(prefix + "CLAUDE")
	if claude == "" {
		claude = "claude"
	}
	defaults, err := loadDefaults(claude, req.Reason)
	if err != nil {
		record(dir, "PermissionDenied", start, req, verdict{Decision: "defer"}, 0, files, err)
		return
	}
	cfg, user := mergeRules(defaults, rules)
	payload, err := json.Marshal(map[string]any{
		"settings":     cfg,
		"user_rules":   user,
		"conversation": conversation(req.Transcript, req.ToolID),
		"cwd":          req.Cwd,
		"tool_name":    req.Tool,
		"tool_input":   req.Input,
		"reason":       req.Reason,
	})
	if err == nil {
		now := time.Now()
		err = savePending(path, pendingDenial{ID: rand.Text(), Tool: req.Tool, Hash: hash, Cwd: req.Cwd, Reason: req.Reason, RuleFiles: files, Payload: payload, Created: now, Expires: now.Add(10 * time.Minute)})
	}
	decision := "pending"
	if err != nil {
		decision = "defer"
	}
	record(dir, "PermissionDenied", start, req, verdict{Decision: decision}, utf8.RuneCount(payload), files, err)
	if err == nil {
		hookOutput(out, "PermissionDenied", map[string]any{"retry": true})
	}
}

var reasonLabel = regexp.MustCompile(`\[([^\[\]\r\n]+)\]`)

func loadDefaults(claude, reason string) (settings, error) {
	var labels []string
	for _, match := range reasonLabel.FindAllStringSubmatch(reason, -1) {
		label := strings.TrimSpace(match[1])
		if label != "" && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	defaults := settings{}
	if len(labels) == 0 {
		return defaults, nil
	}
	// The default hard_deny rule has its own label, independent of the denial.
	const hardLabel = "Data Exfiltration"
	reasonCount := len(labels)
	if !slices.Contains(labels, hardLabel) {
		labels = append(labels, hardLabel)
	}
	configCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i, label := range labels {
		cmd := exec.CommandContext(configCtx, claude, "auto-mode", "defaults", "--label", label)
		cmd.WaitDelay = time.Second
		data, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("auto-mode defaults: %w", err)
		}
		var cfg settings
		if json.Unmarshal(data, &cfg) != nil || cfg["allow"] == nil || cfg["soft_deny"] == nil || cfg["hard_deny"] == nil || cfg["environment"] == nil {
			return nil, errors.New("invalid auto-mode defaults")
		}
		keys := []string{"hard_deny"}
		if i < reasonCount {
			keys = append(keys, "allow", "soft_deny")
		}
		for _, key := range keys {
			for _, rule := range cfg[key] {
				if !slices.Contains(defaults[key], rule) {
					defaults[key] = append(defaults[key], rule)
				}
			}
		}
	}
	return defaults, nil
}

func parseVerdictText(text string) (verdict, bool) {
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if start < 0 || end <= start {
		return verdict{}, false
	}
	raw := text[start : end+1]
	if !json.Valid([]byte(raw)) {
		return verdict{}, false
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.Token()
	var v verdict
	fields := map[string]*string{"decision": &v.Decision, "rule": &v.Rule, "reason": &v.Reason}
	for d.More() {
		key, _ := d.Token()
		value, _ := d.Token()
		dst := fields[key.(string)]
		s, ok := value.(string)
		if dst == nil || !ok {
			return verdict{}, false
		}
		*dst = s
		delete(fields, key.(string))
	}
	return v, len(fields) == 0 && (v.Decision == "allow" || v.Decision == "defer")
}

func stateDir() string {
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		home, e := os.UserHomeDir()
		if e != nil {
			return ""
		}
		root = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(root, "consumer-auto-mode")
}

func record(dir, event string, start time.Time, req request, v verdict, chars int, files []string, err error) {
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, e := os.OpenFile(filepath.Join(dir, "decisions.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	defer f.Close()
	entry := struct {
		verdict
		Event       string    `json:"hook_event_name"`
		Time        time.Time `json:"time"`
		Tool        string    `json:"tool_name"`
		Input       string    `json:"tool_input"`
		Duration    int64     `json:"duration_ms"`
		PromptChars int       `json:"prompt_chars"`
		RuleFiles   []string  `json:"rule_files,omitempty"`
		Error       string    `json:"error"`
	}{verdict: v, Event: event, Time: start, Tool: req.Tool, Duration: time.Since(start).Milliseconds(), PromptChars: chars, RuleFiles: files}
	input := []rune(string(req.Input))
	entry.Input = string(input[:min(len(input), 300)])
	if err != nil {
		entry.Error = err.Error()
	}
	json.NewEncoder(f).Encode(entry)
}
