package instructionrefresh

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const intro = "会話が compact されたため、プロジェクト指示の全文を入れ直します。" +
	"プロジェクト指示は要約の言い換えではなく、以下の全文に従ってください。" +
	"会話で決まったことと依頼されたことは、要約のとおり続けてください。\n\n"
const continuation = "プロジェクト指示の続きです。\n\n"

type hookContext struct {
	Event string `json:"hookEventName"`
	Text  string `json:"additionalContext"`
}

func Run(args []string, input io.Reader, output io.Writer) int {
	data, err := io.ReadAll(input)
	var event object
	if err != nil || !utf8.Valid(data) || decode(data, &event) != nil || event == nil {
		return 0
	}
	if _, subagent := event["agent_id"]; subagent {
		return 0
	}

	home := homeDirectory()
	env := environment{
		stateFile:  sync.OnceValue(func() string { return statePath(event) }),
		projects:   os.Getenv("CLAUDE_CODE_PROJECTS_SESSION") == "1",
		pluginRoot: realPath(filepath.Join(home, ".claude", "plugins"), ""),
		syncedRoot: realPath(filepath.Join(home, ".claude", "plugins", "synced"), ""),
	}
	hook := stringValue(event["hook_event_name"])
	var context string
	switch hook {
	case "SessionStart":
		if len(args) == 1 && (args[0] == "1" || args[0] == "2") {
			context = env.restoreInstructions(event, int(args[0][0]-'0'))
		}
	case "UserPromptSubmit":
		if text := extractInstructions(stringValue(event["prompt"])); text != nil {
			editState(env.stateFile(), func(s *state) struct{} {
				s.Instructions = text
				bodyDigest := digest(withoutSourceSHA(*text))
				s.SourceBodyDigest = &bodyDigest
				return struct{}{}
			})
		}
	case "PostToolUse":
		env.recordTool(event)
	case "PreToolUse":
		context = env.preToolUse(event)
	}
	if env.projects && (hook == "UserPromptSubmit" || hook == "PostToolUse") {
		context, _ = editState(env.stateFile(), func(s *state) string {
			env.recoverLiveContext(event, s)
			return env.liveUpdates(event, s, "")
		})
	}
	if context != "" {
		json.NewEncoder(output).Encode(struct {
			Output hookContext `json:"hookSpecificOutput"`
		}{hookContext{hook, context}})
	}
	return 0
}

func digest(text string) string {
	value := sha256.Sum256([]byte(text))
	return hex.EncodeToString(value[:])
}

var projectInstructions = regexp.MustCompile(`^<project-instructions nonce="([0-9a-fA-F]+)"(?:[[:space:]\p{Z}\x{0085}\x{001c}-\x{001f}][^>]*)?>`)
var sessionContext = regexp.MustCompile(`^<session-context nonce="([0-9a-fA-F]+)">`)
var instructionsStart = regexp.MustCompile(`(?m)^<project-instructions nonce="[0-9a-fA-F]+"`)

func extractInstructions(text string) *string {
	if wrapper := sessionContext.FindStringSubmatchIndex(text); wrapper != nil {
		nonce := text[wrapper[2]:wrapper[3]]
		end := strings.Index(text[wrapper[1]:], `</session-context nonce="`+nonce+`">`)
		if end < 0 {
			return nil
		}
		end += wrapper[1]
		for _, start := range instructionsStart.FindAllStringIndex(text[:end], -1) {
			if start[0] >= wrapper[1] {
				text = text[start[0]:end]
				break
			}
		}
	}
	match := projectInstructions.FindStringSubmatchIndex(text)
	if match == nil {
		return nil
	}
	nonce := text[match[2]:match[3]]
	if body, _, ok := strings.Cut(text[match[1]:], `</project-instructions nonce="`+nonce+`">`); ok {
		body = strip(body)
		return &body
	}
	return nil
}

func firstInstructions(event object) *string {
	var instructions *string
	transcriptEntries(event, func(row object) bool {
		if row["type"] != "user" {
			return true
		}
		for _, text := range textBlocks(fields(row["message"])["content"]) {
			if instructions = extractInstructions(text); instructions != nil {
				break
			}
		}
		return false
	}, `"user"`)
	return instructions
}

func registeredSource(path string) (*string, *string) {
	if path == "" {
		return nil, nil
	}
	raw, ok := readText(strings.TrimSuffix(path, ".json") + ".sources.json")
	var source object
	if !ok || decode([]byte(raw), &source) != nil {
		return nil, nil
	}
	path = stringValue(fields(source["instructions"])["path"])
	if filepath.IsAbs(path) && !inPluginTrash(realPath(path, "")) {
		parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
		parts = slices.DeleteFunc(parts, func(part string) bool { return part == "." })
		prefix := "/"
		if strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "///") {
			prefix = "//"
		}
		path = prefix + strings.Join(parts, "/")
		if text, ok := readText(path); ok && text != "" {
			return &text, &path
		}
	}
	return nil, nil
}

var indented = regexp.MustCompile(`\A([^\n]*\S[^\n]*)\n((?:(?:    [^\n]*|[ \t]*)(?:\n|\z))+)\z`)
var indent = regexp.MustCompile(`(?m)^    `)

func platformLine(text string) (line, instructions string) {
	if parts := indented.FindStringSubmatch(text); parts != nil {
		return parts[1], strip(indent.ReplaceAllString(parts[2], ""))
	}
	return "", text
}

func (env environment) currentInstructions(first *string) (*string, string) {
	if first == nil {
		return nil, ""
	}
	line, instructions := platformLine(*first)
	repo, _, managed := strings.Cut(sourceRevision(instructions), "@")
	if !env.projects || !managed {
		return first, instructions
	}
	current, _ := env.projectSource()
	if used, _, _ := strings.Cut(sourceRevision(current), "@"); used != repo {
		return first, instructions
	}
	body := withPlatformLine(line, current)
	return &body, current
}

func withPlatformLine(line, current string) string {
	body := strip(current)
	if line != "" {
		body = line + "\n\n" + body
	}
	return body
}

func (env environment) restoreInstructions(event object, part int) string {
	if event["source"] != "compact" {
		return ""
	}
	if part == 2 {
		next, _ := editState(env.stateFile(), func(s *state) *string {
			next := s.Continuation
			s.Continuation = nil
			return next
		})
		if next != nil {
			return *next
		}
	}
	text, source := registeredSource(env.stateFile())
	if text == nil {
		text = firstInstructions(event)
	}
	var parts []string
	if part == 1 {
		restored, ok := editState(env.stateFile(), func(s *state) *string {
			body := env.beginCompact(event, s, text, source)
			s.Continuation = new(string)
			if body == nil {
				return nil
			}
			parts = instructionParts(*body)
			if len(parts) == 2 {
				*s.Continuation = parts[1]
			}
			return body
		})
		if ok {
			text = restored
		} else {
			parts = nil
			if source == nil {
				text, _ = env.currentInstructions(text)
			}
		}
	} else if source == nil {
		if text == nil {
			text, _ = editState(env.stateFile(), func(s *state) *string { return s.Instructions })
		}
		text, _ = env.currentInstructions(text)
	}
	if text == nil || *text == "" {
		return ""
	}
	if parts == nil {
		parts = instructionParts(*text)
	}
	if len(parts) == 0 && part == 1 {
		path := env.stateFile()
		if path == "" || os.MkdirAll(filepath.Dir(path), 0777) != nil {
			return ""
		}
		destination := strings.TrimSuffix(path, ".json") + "-instructions.md"
		if os.WriteFile(destination, []byte(*text), 0600) == nil {
			return fmt.Sprintf("プロジェクト指示を書いたファイル %s を Read で読み直してから続けてください。", destination)
		}
	}
	if part <= len(parts) {
		return parts[part-1]
	}
	return ""
}

func instructionParts(text string) []string {
	size := units(text)
	firstBudget := limit - units(intro)
	if size <= firstBudget {
		return []string{intro + text}
	}
	secondBudget := limit - units(continuation)
	if size > firstBudget+secondBudget {
		return nil
	}
	length, offset := 0, 0
	for _, line := range lines(text) {
		length += units(line)
		offset += len(line)
		if length > firstBudget {
			break
		}
		if size-length <= secondBudget {
			return []string{intro + text[:offset], continuation + text[offset:]}
		}
	}
	return nil
}

type indexed[V any] struct {
	keys   []identity
	values map[identity]V
}

func (i *indexed[V]) set(key identity, value V) {
	if i.values == nil {
		i.values = make(map[identity]V)
	}
	if _, exists := i.values[key]; !exists {
		i.keys = append(i.keys, key)
	}
	i.values[key] = value
}

func (env environment) beginCompact(event object, s *state, text, source *string) *string {
	bases := transcriptSkillBases(event, nil)
	for _, base := range s.SkillBases {
		if !inPluginTrash(base) {
			bases[base] = true
		}
	}
	roots := maps.Clone(bases)
	roots[env.pluginRoot] = true

	reads := env.transcriptReads(event, roots, false)
	var files indexed[string]
	active := s.Files.keys
	repeated := s.Compact != nil || reads.compacted
	if repeated {
		active = s.EpochReads
	}
	for _, path := range slices.Concat(active, reads.recent) {
		if !inPluginTrash(path) {
			files.set(env.identity(path), path)
		}
	}
	s.EpochReads = nil
	s.RecoveredReads = false
	var sourceID identity
	if source != nil {
		sourceID = env.identity(realPath(*source, ""))
	}
	s.Omitted = nil
	if repeated {
		omitted := make(map[identity]bool)
		for _, path := range slices.Concat(s.Files.keys, reads.previous) {
			id := env.identity(path)
			if _, active := files.values[id]; active || omitted[id] || id == sourceID || inPluginTrash(path) {
				continue
			}
			omitted[id] = true
			s.Omitted = append(s.Omitted, path)
		}
	}
	s.Files = new(ledger)
	for _, id := range files.keys {
		if id != sourceID {
			s.Files.set(files.values[id], nil)
		}
	}
	skills := make(map[string]bool)
	for base := range bases {
		path := filepath.Join(base, "SKILL.md")
		if _, exists := files.values[env.identity(path)]; !exists {
			skills[path] = true
		}
	}
	if t := env.scanTranscript(event, false); t != nil {
		for _, path := range t.skills.keys {
			if _, exists := files.values[env.identity(path)]; !exists {
				skills[path] = true
			}
		}
	}
	s.SkillMD = new(ledger)
	for _, path := range sortedKeys(skills) {
		if env.identity(path) != sourceID {
			s.SkillMD.set(path, nil)
		}
	}

	s.Sending, s.MarkdownCursor, s.SourceCursor, s.LiveSkills = nil, nil, nil, nil
	s.SkillTranscriptRows, s.PendingSkills = nil, nil
	if repeated {
		for _, name := range s.Before.keys {
			if short := shortName(name); short != name {
				if _, used := s.After.values[short]; used {
					s.After.set(name, nil)
				}
			}
		}
		s.Before = new(ledger)
	}
	for _, name := range s.After.keys {
		s.Before.set(name, s.After.values[name])
	}
	s.After = new(ledger)
	s.SkillReads, s.SkillNotice = nil, nil
	if text == nil {
		text = s.Instructions
	}
	body := ""
	if text != nil {
		instructions := *text
		if source == nil {
			text, instructions = env.currentInstructions(text)
		}
		body = *text
		bodyDigest := digest(withoutSourceSHA(instructions))
		s.SourceBodyDigest = &bodyDigest
		revision := sourceRevision(instructions)
		s.SourceRevision = &revision
	}
	var epoch [16]byte
	rand.Read(epoch[:])
	epoch[6] = (epoch[6] & 0x0f) | 0x40
	epoch[8] = (epoch[8] & 0x3f) | 0x80
	s.Compact = &compactRecord{Epoch: hex.EncodeToString(epoch[:]), Instructions: instructionSource{source, digest(body)}}
	env.publish(s)
	return text
}

func (env environment) publish(s *state) {
	if s.Compact == nil {
		return
	}
	paths := make(map[string]any)
	manifests := make(manifests)
	for _, list := range []*ledger{s.Files, s.SkillMD} {
		if list != nil {
			for _, path := range list.keys {
				if inPluginTrash(path) {
					continue
				}
				current := currentMarkdown(env.identity(path), path, manifests)
				paths[current] = list.values[path]
			}
		}
	}
	s.Compact.Pending = []string{}
	s.Compact.Delivered = make(map[string]*string)
	for _, path := range sortedKeys(paths) {
		switch value := paths[path].(type) {
		case nil:
			s.Compact.Pending = append(s.Compact.Pending, path)
		case bool:
			if value {
				s.Compact.Pending = append(s.Compact.Pending, path)
			}
		case string:
			s.Compact.Delivered[path] = nil
			if value != "" {
				if raw, err := os.ReadFile(path); err == nil && digest(string(raw)) == value {
					s.Compact.Delivered[path] = &value
				}
			}
		}
	}
}
