package instructionrefresh

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

type transcript struct {
	before, after ledger
	attached      map[string]bool
	files         map[identity]map[string]bool
	skills        ledger
}

func transcriptEntries(event object, visit func(object) bool, markers ...string) error {
	file, err := os.Open(stringValue(event["transcript_path"]))
	if err != nil {
		return err
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) != 0 {
			if !utf8.Valid(line) {
				return errors.New("invalid UTF-8 in transcript")
			}
			for record := range bytes.SplitSeq(line, []byte{'\r'}) {
				for _, marker := range markers {
					if bytes.Contains(record, []byte(marker)) {
						var row object
						if decode(record, &row) == nil && row != nil && !visit(row) {
							return nil
						}
						break
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func textBlocks(content any) []string {
	if text, ok := content.(string); ok {
		return []string{text}
	}
	var texts []string
	for _, item := range array(content) {
		block := fields(item)
		if text, ok := block["text"].(string); block["type"] == "text" && ok {
			texts = append(texts, text)
		}
	}
	return texts
}

func toolUses(row object) []object {
	var calls []object
	for _, item := range array(fields(row["message"])["content"]) {
		if call := fields(item); call["type"] == "tool_use" {
			calls = append(calls, call)
		}
	}
	return calls
}

func rowCWD(row, event object) string {
	if cwd := stringValue(row["cwd"]); cwd != "" {
		return cwd
	}
	return stringValue(event["cwd"])
}

func boundary(row object) bool {
	return row["type"] == "system" && row["subtype"] == "compact_boundary"
}

func (env environment) scanTranscript(event object) *transcript {
	t := transcript{attached: make(map[string]bool), files: make(map[identity]map[string]bool)}
	compacted := false
	err := transcriptEntries(event, func(row object) bool {
		switch {
		case boundary(row):
			for _, name := range t.after.keys {
				t.before.set(name, nil)
			}
			t.after = ledger{}
			clear(t.attached)
			clear(t.files)
			t.skills = ledger{}
			compacted = true
		case row["type"] == "assistant":
			for _, call := range toolUses(row) {
				if name := stringValue(fields(call["input"])["skill"]); call["name"] == "Skill" && name != "" {
					t.after.set(name, nil)
				}
			}
		case row["type"] == "attachment" && compacted:
			a := fields(row["attachment"])
			cwd := rowCWD(row, event)
			switch a["type"] {
			case "invoked_skills":
				for _, item := range array(a["skills"]) {
					skill := fields(item)
					if name, ok := skill["name"].(string); ok {
						t.attached[name] = true
					}
					if content, ok := skill["content"].(string); ok {
						line, body, _ := strings.Cut(content, "\n")
						for _, base := range skillBases(line, cwd) {
							t.skills.set(filepath.Join(base, "SKILL.md"), body)
						}
					}
				}
			case "file":
				name, ok := a["filename"].(string)
				if !ok {
					break
				}
				path := realPath(name, cwd)
				file := fields(fields(a["content"])["file"])
				total, hasTotal := integer(file["totalLines"])
				count, countOK := numberValue(file["numLines"])
				start, startOK := numberValue(file["startLine"])
				content, hasContent := file["content"].(string)
				if path != "" && startOK && start == 1 && hasTotal && countOK && count == float64(total) &&
					!truth(file["truncatedByTokenCap"]) && hasContent {
					id := env.identity(path)
					if t.files[id] == nil {
						t.files[id] = make(map[string]bool)
					}
					t.files[id][content] = true
				}
			}
		}
		return true
	}, `"compact_boundary"`, `"Skill"`, `"attachment"`)
	if err != nil {
		return nil
	}
	return &t
}

func numberValue(value any) (float64, bool) {
	switch value := value.(type) {
	case json.Number:
		n, err := value.Float64()
		return n, err == nil
	case bool:
		if value {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

var skillBase = regexp.MustCompile(`(?m)^Base directory for this skill: (.+)$`)

func skillBases(content any, cwd string) []string {
	var paths []string
	for _, text := range textBlocks(content) {
		for _, match := range skillBase.FindAllStringSubmatch(text, -1) {
			if path := realPath(strip(match[1]), cwd); path != "" {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

func transcriptSkillBases(event object, named map[string]string) map[string]bool {
	calls := make(map[string]string)
	bases := make(map[string]bool)
	transcriptEntries(event, func(row object) bool {
		content := fields(row["message"])["content"]
		cwd := rowCWD(row, event)
		switch row["type"] {
		case "assistant":
			for _, call := range toolUses(row) {
				if id := stringValue(call["id"]); call["name"] == "Skill" && id != "" {
					calls[id] = stringValue(fields(call["input"])["skill"])
				}
			}
		case "user":
			if row["isMeta"] == true {
				for _, base := range skillBases(content, cwd) {
					bases[base] = true
				}
			}
			for _, item := range array(content) {
				block := fields(item)
				name, found := calls[stringValue(block["tool_use_id"])]
				if !found || block["type"] != "tool_result" || truth(block["is_error"]) {
					continue
				}
				for _, base := range skillBases(block["content"], cwd) {
					if named != nil && name != "" {
						named[name] = base
					}
					bases[base] = true
				}
			}
		}
		return true
	}, `"Skill"`, "Base directory for this skill")
	return bases
}

type observedRead struct {
	path    string
	version string
}

type toolCall struct {
	name string
	args object
	cwd  string
}

func failed(result object) bool {
	return truth(result["is_error"]) || truth(result["isError"]) || result["success"] == false
}

func (env environment) transcriptReads(event object, roots map[string]bool, afterBoundary bool, observed *indexed[observedRead]) []string {
	calls := make(map[string]toolCall)
	manifests := make(manifests)
	var recent []string
	compacted := !afterBoundary
	transcriptEntries(event, func(row object) bool {
		if (afterBoundary || observed != nil) && boundary(row) {
			if observed != nil {
				*observed = indexed[observedRead]{}
			}
			clear(calls)
			recent = nil
			compacted = true
		}
		if !compacted {
			return true
		}
		cwd := rowCWD(row, event)
		if row["type"] == "assistant" {
			for _, call := range toolUses(row) {
				name, id := stringValue(call["name"]), stringValue(call["id"])
				if id != "" && (name == "Read" || name == "Bash") {
					calls[id] = toolCall{name, fields(call["input"]), cwd}
				}
			}
		}
		result := fields(row["toolUseResult"])
		if row["type"] != "user" || failed(result) {
			return true
		}
		for _, item := range array(fields(row["message"])["content"]) {
			block := fields(item)
			if block["type"] != "tool_result" || truth(block["is_error"]) {
				continue
			}
			id := stringValue(block["tool_use_id"])
			call, found := calls[id]
			if !found {
				continue
			}
			delete(calls, id)
			if call.cwd == "" {
				call.cwd = cwd
			}
			var path string
			var shown any
			if call.name == "Read" {
				file := fields(result["file"])
				if _, ok := integer(file["totalLines"]); !ok {
					continue
				}
				path = wholeRead(call.args, result, call.cwd)
				shown = valueOr(file, "content", block["content"])
			} else {
				_, path = bashOutput(result, stringValue(call.args["command"]), call.cwd)
				shown = result["stdout"]
			}
			if !markdownPath(path, roots) {
				continue
			}
			if observed != nil {
				if text, ok := shown.(string); ok {
					if call.name == "Bash" {
						text = catContent(path, text)
					}
					observed.set(env.identity(path), observedRead{path, digest(text)})
				}
			} else {
				if !afterBoundary {
					path = currentMarkdown(env.identity(path), path, manifests)
				}
				recent = append(recent, path)
			}
		}
		return true
	}, `"Read"`, `"Bash"`, `"tool_result"`, `"compact_boundary"`)
	return recent
}

func valueOr(obj object, key string, fallback any) any {
	if value, exists := obj[key]; exists {
		return value
	}
	return fallback
}
