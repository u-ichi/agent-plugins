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
	"strconv"
	"strings"
	"unicode/utf8"
)

type transcript struct {
	before, after ledger
	attached      map[string]bool
	files         indexed[observedRead]
	previousFiles map[identity]bool
	reads         epochReads
	skills        ledger
	skillNames    map[string]string
	instructions  string
	notices       []string
	compacted     bool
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

const instructionUpdate = "プロジェクト指示が更新されたので、hook が今の全文を差し込みます"

var deliveredHeader = regexp.MustCompile(`(?:\A|\n\n)(` + instructionUpdate + `|hook が (?:plugin の現在の Markdown |skill の現在の本文|plugin「[^\n]+?」の現在のバージョン [^\n]+? の Markdown )を差し込みます)（([0-9]+)/([0-9]+)、(/[^\n]+?)）。[^\n]*\n\n`)
var deliveredNotice = regexp.MustCompile(`(?:\A|\n\n)(?:会話が compact された後[^\n]+|plugin「[^\n]+)Skill ツールで呼び直すか、(/[^\n]+/SKILL\.md) を Read してください。`)

type deliveredParts struct {
	next, total int
	body        strings.Builder
}

func (env environment) collectHook(t *transcript, parts map[string]*deliveredParts, text string) {
	if body, ok := strings.CutPrefix(text, intro); ok {
		t.instructions = body
		return
	}
	if body, ok := strings.CutPrefix(text, continuation); ok && t.instructions != "" {
		t.instructions += body
		return
	}
	if names, ok := strings.CutPrefix(text, "会話が compact された後、前に呼んだ skill「"); ok {
		if list, _, ok := strings.Cut(names, "」が付け直されていません。"); ok {
			t.notices = append(t.notices, strings.Split(list, "、")...)
		}
	}
	for _, match := range deliveredNotice.FindAllStringSubmatch(text, -1) {
		path := realPath(match[1], "")
		if beneath(path, env.syncedRoot) && !inPluginTrash(path) {
			read := observedRead{path: path, version: notifiedPrefix}
			if raw, ok := readText(path); ok {
				read = observedMarkdown(path, raw)
				read.version = notifiedPrefix + read.version
			}
			t.files.set(env.identity(path), read)
		}
		text = strings.Replace(text, match[0], "", 1)
	}
	headers := deliveredHeader.FindAllStringSubmatchIndex(text, -1)
	for i, h := range headers {
		index, _ := strconv.Atoi(text[h[4]:h[5]])
		total, _ := strconv.Atoi(text[h[6]:h[7]])
		path := text[h[8]:h[9]]
		if index == 1 {
			parts[path] = &deliveredParts{next: 1, total: total}
		}
		p := parts[path]
		if p == nil || index != p.next || total != p.total {
			continue
		}
		end := len(text)
		if i+1 < len(headers) {
			end = headers[i+1][0]
		}
		p.body.WriteString(text[h[1]:end])
		p.next++
		if index != total {
			continue
		}
		delete(parts, path)
		if text[h[2]:h[3]] == instructionUpdate {
			t.instructions = p.body.String()
		} else if markdownPath(path, map[string]bool{env.syncedRoot: true}) {
			t.files.set(env.identity(path), observedMarkdown(path, p.body.String()))
		}
	}
}

func (env environment) scanTranscript(event object, recoverReads bool) *transcript {
	t := transcript{attached: make(map[string]bool), skillNames: make(map[string]string)}
	parts := make(map[string]*deliveredParts)
	files := make(map[identity]bool)
	markers := []string{`"compact_boundary"`, `"Skill"`, `"attachment"`}
	var read func(object) bool
	if recoverReads {
		read = env.readVisitor(event, map[string]bool{env.syncedRoot: true}, false, &t.reads, &t.files)
		markers = append(markers, `"Read"`, `"Bash"`, `"tool_result"`)
	}
	err := transcriptEntries(event, func(row object) bool {
		if read != nil {
			read(row)
		}
		switch {
		case boundary(row):
			nextBefore := ledger{}
			for name := range t.attached {
				nextBefore.set(name, nil)
			}
			for _, name := range t.after.keys {
				nextBefore.set(name, nil)
			}
			t.before = nextBefore
			t.after = ledger{}
			clear(t.attached)
			t.previousFiles, files = files, make(map[identity]bool)
			t.files = indexed[observedRead]{}
			t.instructions = ""
			t.notices = nil
			clear(parts)
			clear(t.skillNames)
			t.skills = ledger{}
			t.compacted = true
		case row["type"] == "assistant":
			for _, call := range toolUses(row) {
				if name := stringValue(fields(call["input"])["skill"]); call["name"] == "Skill" && name != "" {
					t.after.set(name, nil)
				}
			}
		case row["type"] == "attachment":
			a := fields(row["attachment"])
			cwd := rowCWD(row, event)
			if recoverReads && a["type"] == "hook_additional_context" {
				for _, item := range array(a["content"]) {
					env.collectHook(&t, parts, stringValue(item))
				}
			}
			if !t.compacted {
				return true
			}
			switch a["type"] {
			case "invoked_skills":
				for _, item := range array(a["skills"]) {
					skill := fields(item)
					name := stringValue(skill["name"])
					if content, ok := skill["content"].(string); ok {
						line, body, _ := strings.Cut(content, "\n")
						for _, base := range skillBases(line, cwd) {
							path := filepath.Join(base, "SKILL.md")
							name = env.qualifiedSkill(name, path)
							t.skills.set(path, body)
							t.skillNames[path] = name
						}
					}
					if name != "" {
						t.attached[name] = true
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
				if path != "" && !inPluginTrash(path) && startOK && start == 1 && hasTotal && countOK && count == float64(total) &&
					!truth(file["truncatedByTokenCap"]) && hasContent {
					id := env.identity(path)
					files[id] = true
					t.files.set(id, observedMarkdown(path, content))
				}
			}
		}
		return true
	}, markers...)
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
			if path := realPath(strip(match[1]), cwd); path != "" && !inPluginTrash(path) {
				paths = append(paths, path)
			}
		}
	}
	return paths
}

func matchSkillName(base string, sourceID string, calls map[string]string, recent []string) string {
	if name := calls[sourceID]; name != "" {
		return name
	}
	folder := filepath.Base(base)
	for i := len(recent) - 1; i >= 0; i-- {
		if shortName(recent[i]) == folder {
			return recent[i]
		}
	}
	return folder
}

func transcriptSkillBases(event object, named map[string]string) map[string]bool {
	calls := make(map[string]string)
	var recent []string
	bases := make(map[string]bool)
	transcriptEntries(event, func(row object) bool {
		content := fields(row["message"])["content"]
		cwd := rowCWD(row, event)
		switch row["type"] {
		case "assistant":
			for _, call := range toolUses(row) {
				if id := stringValue(call["id"]); call["name"] == "Skill" && id != "" {
					name := stringValue(fields(call["input"])["skill"])
					calls[id] = name
					if name != "" {
						recent = append(recent, name)
					}
				}
			}
		case "user":
			if row["isMeta"] == true {
				sourceID := stringValue(row["sourceToolUseID"])
				for _, text := range textBlocks(content) {
					line, _, _ := strings.Cut(text, "\n")
					for _, base := range skillBases(line, cwd) {
						if named != nil {
							if name := matchSkillName(base, sourceID, calls, recent); name != "" {
								named[name] = base
							}
						}
						bases[base] = true
					}
				}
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

type observedSkill struct {
	id   string
	name string
	base string
	path string
	body string
}

func transcriptSkills(event object, after int) ([]observedSkill, []string, int) {
	var observed []observedSkill
	rows := 0
	bases := make(map[string]bool)
	calls := make(map[string]string)
	var recent []string
	transcriptEntries(event, func(row object) bool {
		rows++
		if boundary(row) {
			observed = nil
			clear(calls)
			recent = nil
			return true
		}
		content := fields(row["message"])["content"]
		cwd := rowCWD(row, event)
		switch row["type"] {
		case "assistant":
			for _, call := range toolUses(row) {
				if id := stringValue(call["id"]); call["name"] == "Skill" && id != "" {
					name := stringValue(fields(call["input"])["skill"])
					calls[id] = name
					if name != "" {
						recent = append(recent, name)
					}
				}
			}
		case "user":
			recordDelivery := func(raw any, id string) {
				for _, text := range textBlocks(raw) {
					line, body, _ := strings.Cut(text, "\n")
					for _, base := range skillBases(line, cwd) {
						bases[base] = true
						if rows > after {
							name := matchSkillName(base, id, calls, recent)
							path := filepath.Join(base, "SKILL.md")
							observed = append(observed, observedSkill{id, name, base, path, body})
						}
					}
				}
			}
			if row["isMeta"] == true {
				recordDelivery(content, stringValue(row["sourceToolUseID"]))
			}
			if failed(fields(row["toolUseResult"])) {
				return true
			}
			for _, item := range array(content) {
				block := fields(item)
				id := stringValue(block["tool_use_id"])
				_, found := calls[id]
				if !found || block["type"] != "tool_result" || truth(block["is_error"]) {
					continue
				}
				recordDelivery(block["content"], id)
			}
		}
		return true
	}, `"compact_boundary"`, `"Skill"`, "Base directory for this skill")
	return observed, sortedKeys(bases), rows
}

type observedRead struct {
	path     string
	version  string
	rendered string
}

func observedMarkdown(path, text string) observedRead {
	read := observedRead{path: path, version: digest(text)}
	if filepath.Base(path) == "SKILL.md" {
		read.rendered = renderSkill(text, path)
	}
	return read
}

type toolCall struct {
	name string
	args object
	cwd  string
}

func failed(result object) bool {
	return truth(result["is_error"]) || truth(result["isError"]) || result["success"] == false
}

type epochReads struct {
	compacted        bool
	previous, recent []string
}

func (env environment) transcriptReads(event object, roots map[string]bool, afterBoundary bool) epochReads {
	var reads epochReads
	transcriptEntries(event, env.readVisitor(event, roots, afterBoundary, &reads, nil),
		`"Read"`, `"Bash"`, `"tool_result"`, `"compact_boundary"`)
	return reads
}

func (env environment) readVisitor(event object, roots map[string]bool, afterBoundary bool, reads *epochReads, observed *indexed[observedRead]) func(object) bool {
	calls := make(map[string]toolCall)
	manifests := make(manifests)
	recordRead := func(path string, shown any) {
		id := env.identity(path)
		if observed != nil {
			if text, ok := shown.(string); ok {
				observed.set(id, observedMarkdown(path, text))
			}
		}
		if !afterBoundary {
			path = currentMarkdown(id, path, manifests)
		}
		reads.recent = append(reads.recent, path)
	}
	compacted := !afterBoundary
	return func(row object) bool {
		if boundary(row) {
			reads.compacted = true
			if !afterBoundary {
				reads.previous = reads.recent
			}
			clear(calls)
			reads.recent = nil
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
			if call.name == "Read" {
				file := fields(result["file"])
				if _, ok := integer(file["totalLines"]); !ok {
					continue
				}
				if path := wholeRead(call.args, result, call.cwd); markdownPath(path, roots) {
					recordRead(path, valueOr(file, "content", block["content"]))
				}
				continue
			}
			command := stringValue(call.args["command"])
			stdout, cat := bashOutput(result, command, call.cwd)
			if cat != "" {
				if markdownPath(cat, roots) {
					if observed != nil {
						stdout = catContent(cat, stdout)
					}
					recordRead(cat, stdout)
				}
				continue
			}
			if afterBoundary {
				continue
			}
			matches := recordBash(command, stdout, "", call.cwd, roots, false)
			if len(matches) == 0 && utf8.RuneCountInString(strings.TrimRight(stdout, "\n")) >= 200 {
				if path := env.substitutedCat(command, manifests); path != "" {
					recordRead(path, catContent(path, stdout))
				}
			}
			for _, matched := range matches {
				if observed == nil {
					recordRead(matched, nil)
				} else if raw, ok := readText(matched); ok {
					recordRead(matched, raw)
				}
			}
		}
		return true
	}
}

var latestCat = regexp.MustCompile(`^\s*cat\s+"?\$\(ls\s+-[td]+\s+(\S+)(?:\s+2>/dev/null)?\s*\|\s*head\s+-(?:n\s*)?1\)"?\s*$`)

func (env environment) substitutedCat(command string, manifests manifests) string {
	match := latestCat.FindStringSubmatch(command)
	if match == nil {
		return ""
	}
	pattern := realPath(match[1], "")
	id := env.identity(pattern)
	if id.account == "" || !strings.HasSuffix(id.plugin, "*") || !strings.HasSuffix(id.relative, ".md") {
		return ""
	}
	id.plugin = strings.TrimSuffix(id.plugin, "*")
	path := currentMarkdown(id, "", manifests)
	if isFile(path) && !inPluginTrash(realPath(path, "")) {
		return path
	}
	return ""
}

func valueOr(obj object, key string, fallback any) any {
	if value, exists := obj[key]; exists {
		return value
	}
	return fallback
}
