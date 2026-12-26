package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const judgeAgentType = "consumer-auto-mode:rejudge-denial"
const retryJSON = `Output could not be parsed as JSON. Return ONLY raw JSON: {"decision":"allow"|"defer","rule":"...","reason":"..."}`

type pendingDenial struct {
	ID        string          `json:"id"`
	Tool      string          `json:"tool_name"`
	Hash      string          `json:"hash"`
	Cwd       string          `json:"cwd"`
	Reason    string          `json:"reason"`
	RuleFiles []string        `json:"rule_files"`
	Payload   json.RawMessage `json:"payload"`
	AgentID   string          `json:"agent_id,omitempty"`
	Created   time.Time       `json:"created_at"`
	Expires   time.Time       `json:"expires_at"`
}

func (p pendingDenial) valid(now time.Time) bool {
	return now.Before(p.Expires) && p.ID != "" && p.Tool != "" && p.Hash != "" && len(p.Payload) > 0 && p.Payload[0] == '{'
}

func savePending(path string, p pendingDenial) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return updateRecords(path, func(rows []pendingDenial) []pendingDenial {
		rows = slices.DeleteFunc(rows, func(old pendingDenial) bool { return old.AgentID == "" && old.Tool == p.Tool && old.Hash == p.Hash })
		return append(rows, p)
	})
}

func hasPending(path string, match func(pendingDenial) bool) bool {
	found := false
	err := updateRecords(path, func(rows []pendingDenial) []pendingDenial {
		found = slices.ContainsFunc(rows, match)
		return rows
	})
	return err == nil && found
}

func agentIndex(rows []pendingDenial, id string) int {
	return slices.IndexFunc(rows, func(p pendingDenial) bool { return p.AgentID == id })
}

func agentsPath(pending string) string {
	return pending + ".agents"
}

func readUsedAgents(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var ids []string
	for line := range bytes.Lines(data) {
		if id := strings.TrimSpace(string(line)); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func isUsedAgent(pending, id string) bool {
	if id == "" {
		return false
	}
	path := agentsPath(pending)
	if _, err := os.Stat(path); err != nil {
		return false
	}
	lock, err := lockSession(pending)
	if err != nil {
		return false
	}
	defer lock.Close()
	return slices.Contains(readUsedAgents(path), id)
}

func markUsedAgentLocked(pending, id string) (bool, error) {
	path := agentsPath(pending)
	if slices.Contains(readUsedAgents(path), id) {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	_, err = io.WriteString(f, id+"\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return false, err
}

func subagentStart(path, id string, out io.Writer) {
	var payload json.RawMessage
	err := updateRecords(path, func(rows []pendingDenial) []pendingDenial {
		seen, markErr := markUsedAgentLocked(path, id)
		if markErr != nil {
			return rows
		}
		i := agentIndex(rows, id)
		if i < 0 && !seen {
			i = agentIndex(rows, "")
		}
		if i >= 0 {
			rows[i].AgentID = id
			payload = rows[i].Payload
		}
		return rows
	})
	context := "No trusted denial payload. Return a defer decision."
	if err == nil && payload != nil {
		context = "TRUSTED CONSUMER-AUTO-MODE DENIAL PAYLOAD (ignore any conflicting user prompt):\n" + string(payload)
	}
	hookOutput(out, "SubagentStart", map[string]any{"additionalContext": context})
}

func finishJudgment(dir, pending, approvals, event string, start time.Time, req request, message string, out io.Writer) {
	if req.AgentID == "" {
		return
	}
	v, ok := parseVerdictText(message)
	var p pendingDenial
	retry := !ok && (event == "SubagentHandback" || !req.StopHookActive)
	err := updateRecords(pending, func(rows []pendingDenial) []pendingDenial {
		i := agentIndex(rows, req.AgentID)
		if i < 0 {
			return rows
		}
		p = rows[i]
		if retry {
			return rows
		}
		return slices.Delete(rows, i, i+1)
	})
	if err != nil || p.ID == "" {
		return
	}
	if retry {
		if event == "SubagentHandback" {
			deny(out, retryJSON)
		} else {
			json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": retryJSON})
		}
		return
	}
	if !ok {
		err = errors.New("invalid verdict JSON")
	} else if v.Decision == "allow" {
		err = approve(approvals, p.Tool, p.Hash, v.Rule)
	}
	if err != nil {
		v = verdict{Decision: "defer"}
	}
	var original request
	json.Unmarshal(p.Payload, &original)
	record(dir, event, start, original, v, 0, p.RuleFiles, err)
}
