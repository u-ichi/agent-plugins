package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const transcriptLineLimit = 2000
const maxDriftLogBytes = 1 << 20

type skillInput struct {
	Skill string `json:"skill"`
}

type hookInput struct {
	ToolName       string     `json:"tool_name"`
	ToolInput      skillInput `json:"tool_input"`
	SessionID      string     `json:"session_id"`
	TranscriptPath string     `json:"transcript_path"`
	PromptID       string     `json:"prompt_id"`
}

type transcriptRecord struct {
	PromptID                string `json:"promptId"`
	UUID                    string `json:"uuid"`
	Type                    string `json:"type"`
	IsSidechain             bool   `json:"isSidechain"`
	IsMeta                  bool   `json:"isMeta"`
	PromptSource            string `json:"promptSource"`
	SourceToolAssistantUUID string `json:"sourceToolAssistantUUID"`
	Origin                  struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

var publicarIntent = regexp.MustCompile(`(?i)publicar|publicar に出|publicar deploy|デプロイして|デプロイする|アップロードして|アップロードする|共有して|公開して|配信して|publish して|publish する|share して|share する|deploy して|deploy する`)

func isPublicarSkill(name string) bool {
	switch name {
	case "publicar:publicar-deploy", "publicar-deploy", "publicar:publicar-comment-loop", "publicar-comment-loop":
		return true
	}
	return false
}

func runSkillChainGuard() {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		logDrift("", "hook input unreadable")
		return
	}

	var input hookInput
	if err := json.Unmarshal(data, &input); err != nil {
		logDrift(input.SessionID, "hook input parse failed")
		return
	}
	current := input.ToolInput.Skill
	if input.ToolName != "Skill" || !isPublicarSkill(current) {
		return
	}
	if input.PromptID == "" || input.TranscriptPath == "" {
		logDrift(input.SessionID, "missing prompt_id or transcript_path")
		return
	}

	transcript, err := os.Open(input.TranscriptPath)
	if err != nil {
		logDrift(input.SessionID, "transcript unreadable: "+input.TranscriptPath)
		return
	}
	defer transcript.Close()

	records, err := readTranscript(transcript, input.PromptID)
	if err != nil {
		logDrift(input.SessionID, "transcript parse failed")
		return
	}
	if len(records) == 0 {
		logDrift(input.SessionID, "no transcript records for prompt_id")
		return
	}

	previous, err := previousSkillWithoutIntent(records, input.PromptID, current)
	if err != nil {
		logDrift(input.SessionID, "transcript parse failed")
		return
	}
	if previous == "" || isPublicarSkill(previous) {
		return
	}

	type hookDecision struct {
		Event    string `json:"hookEventName"`
		Decision string `json:"permissionDecision"`
		Reason   string `json:"permissionDecisionReason"`
	}
	output := struct {
		HookSpecificOutput hookDecision `json:"hookSpecificOutput"`
	}{
		HookSpecificOutput: hookDecision{
			Event:    "PreToolUse",
			Decision: "deny",
			Reason: fmt.Sprintf(
				"ユーザー発話に publicar 系の指示が無いまま %s 完了直後に %s を発火しようとしました。明示指示があるまで待機してください。",
				previous, current,
			),
		},
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(output); err != nil {
		logDrift(input.SessionID, "hook output write failed")
	}
}

func readTranscript(transcript *os.File, promptID string) ([]transcriptRecord, error) {
	tail, err := transcriptTail(transcript)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(tail)
	var records []transcriptRecord
	for {
		var record transcriptRecord
		err := decoder.Decode(&record)
		if errors.Is(err, io.EOF) {
			return records, nil
		}
		if err != nil {
			return nil, err
		}
		if record.PromptID == promptID || (record.Type == "assistant" && !record.IsSidechain) {
			records = append(records, record)
		}
	}
}

func transcriptTail(transcript *os.File) (io.Reader, error) {
	end, err := transcript.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	var chunk [32 * 1024]byte
	remaining := transcriptLineLimit
	for cursor := end; cursor > 0; {
		start := max(0, cursor-int64(len(chunk)))
		n, err := transcript.ReadAt(chunk[:cursor-start], start)
		if err != nil {
			return nil, err
		}
		// A newline at EOF terminates the last line rather than starting another.
		for i := int(min(int64(n-1), end-start-2)); i >= 0; i-- {
			if chunk[i] == '\n' {
				remaining--
				if remaining == 0 {
					offset := start + int64(i) + 1
					return io.NewSectionReader(transcript, offset, end-offset), nil
				}
			}
		}
		cursor = start
	}
	return io.NewSectionReader(transcript, 0, end), nil
}

func previousSkillWithoutIntent(records []transcriptRecord, promptID, current string) (string, error) {
	sourceUUIDs := make(map[string]struct{})
	for _, record := range records {
		if record.PromptID != promptID {
			continue
		}
		if record.SourceToolAssistantUUID != "" {
			sourceUUIDs[record.SourceToolAssistantUUID] = struct{}{}
		}
		if record.Message.Role != "user" || record.IsMeta ||
			(record.Origin.Kind != "human" && record.PromptSource != "typed" && record.PromptSource != "sdk") {
			continue
		}
		intent, err := hasPublicarIntent(record.Message.Content)
		if err != nil || intent {
			return "", err
		}
	}

	for i := len(records) - 1; i >= 0; i-- {
		record := records[i]
		if _, related := sourceUUIDs[record.UUID]; !related || record.Message.Role != "assistant" {
			continue
		}
		content := record.Message.Content
		if len(content) == 0 || content[0] != '[' {
			continue
		}
		var blocks []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(content, &blocks); err != nil {
			return "", err
		}
		for j := len(blocks) - 1; j >= 0; j-- {
			block := blocks[j]
			if block.Type != "tool_use" || block.Name != "Skill" || len(block.Input) == 0 {
				continue
			}
			var input skillInput
			if err := json.Unmarshal(block.Input, &input); err != nil {
				return "", err
			}
			if input.Skill != "" && input.Skill != current {
				return input.Skill, nil
			}
		}
	}
	return "", nil
}

func hasPublicarIntent(content json.RawMessage) (bool, error) {
	if len(content) == 0 {
		return false, nil
	}
	switch content[0] {
	case '"':
		var value string
		err := json.Unmarshal(content, &value)
		return publicarIntent.MatchString(value), err
	case '[':
		var blocks []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(content, &blocks); err != nil {
			return false, err
		}
		for _, block := range blocks {
			if publicarIntent.MatchString(block.Text) {
				return true, nil
			}
		}
	}
	return false, nil
}

func logDrift(sessionID, reason string) {
	base := os.Getenv("TMPDIR")
	if base == "" {
		base = "/tmp"
	}
	dir := filepath.Join(base, "claude-publicar-chain-guard")
	if err := os.MkdirAll(dir, 0777); err != nil {
		return
	}
	path := filepath.Join(dir, "drift.log")
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() > maxDriftLogBytes {
		trimDriftLog(path)
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0666)
	if err != nil {
		return
	}
	defer log.Close()
	fmt.Fprintf(log, "%s\t%s\t%s\n", time.Now().UTC().Format(time.RFC3339), sessionID, reason)
}

func trimDriftLog(path string) {
	log, err := os.Open(path)
	if err != nil {
		return
	}
	defer log.Close()
	if _, err := log.Seek(-maxDriftLogBytes, io.SeekEnd); err != nil {
		return
	}

	tail, err := os.CreateTemp(filepath.Dir(path), ".drift-*")
	if err != nil {
		return
	}
	defer os.Remove(tail.Name())
	_, copyErr := io.CopyN(tail, log, maxDriftLogBytes)
	if closeErr := tail.Close(); copyErr == nil && closeErr == nil {
		os.Rename(tail.Name(), path)
	}
}
