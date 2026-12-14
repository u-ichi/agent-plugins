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

	"projectconfigcore/internal/binding"
)

const intro = "会話が compact されたため、プロジェクト指示の全文を入れ直します。" +
	"プロジェクト指示は要約の言い換えではなく、以下の全文に従ってください。" +
	"会話で決まったことと依頼されたことは、要約のとおり続けてください。\n\n"
const continuation = "プロジェクト指示の続きです。\n\n"
const initialIntro = "プロジェクト指示の全文です。以下の指示に従ってください。\n\n"

type hookContext struct {
	Event string `json:"hookEventName"`
	Text  string `json:"additionalContext"`
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func buildEnvironment(event object) environment {
	home := homeDirectory()
	cwd := stringValue(event["cwd"])
	var wb *binding.WorktreeBinding
	if cwd != "" {
		wb, _ = binding.Lookup(cwd)
	}
	claudeProjects := os.Getenv("CLAUDE_CODE_PROJECTS_SESSION") == "1"
	localProject := !claudeProjects && (os.Getenv("ORCA_PROJECTS_SESSION") == "1" ||
		os.Getenv("PROJECT_CONFIG_CORE_INSTRUCTIONS_FILE") != "" ||
		wb != nil)
	localSkills := strings.TrimSpace(os.Getenv("PROJECT_CONFIG_CORE_SKILLS_ROOT"))
	if localSkills != "" {
		localSkills = realPath(localSkills, cwd)
	} else if wb != nil && wb.SkillsRoot != "" {
		localSkills = realPath(wb.SkillsRoot, cwd)
	}
	return environment{
		stateFile:       sync.OnceValue(func() string { return statePath(event) }),
		projects:        claudeProjects || localProject,
		claudeProjects:  claudeProjects,
		localProject:    localProject,
		pluginRoot:      realPath(filepath.Join(home, ".claude", "plugins"), ""),
		syncedRoot:      realPath(filepath.Join(home, ".claude", "plugins", "synced"), ""),
		localSkillsRoot: localSkills,
		worktreeBinding: wb,
	}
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
	if truth(event["isSubagent"]) || stringValue(event["parentConversationId"]) != "" {
		return 0
	}

	if isAntigravityEvent(event) {
		return runAntigravity(event, output)
	}

	env := buildEnvironment(event)
	hook := firstNonEmpty(stringValue(event["hook_event_name"]), stringValue(event["hookEventName"]))
	var context string
	switch hook {
	case "SessionStart":
		if len(args) == 1 && (args[0] == "1" || args[0] == "2") {
			context = env.restoreInstructions(event, int(args[0][0]-'0'))
		} else if len(args) == 0 && env.localProject && event["source"] != "compact" {
			context = env.initialLocalInstructions(event)
		}
	case "UserPromptSubmit":
		if text := extractInstructions(stringValue(event["prompt"])); text != nil {
			editState(env.stateFile(), func(s *state) struct{} {
				s.Instructions = text
				s.InitialDelivered = true
				return struct{}{}
			})
		} else if env.localProject {
			context = env.initialLocalInstructions(event)
		}
	case "PostToolUse":
		env.recordTool(event)
	case "PreToolUse":
		context = env.preToolUse(event)
	}
	if context == "" && env.projects && (hook == "UserPromptSubmit" || hook == "PostToolUse") {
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

func (env environment) initialLocalInstructions(event object) string {
	if firstInstructions(event) != nil {
		return ""
	}
	source, sourcePath := env.projectSource()
	if source == "" {
		return ""
	}
	rev := sourceRevisionOrDigest(source)
	out, _ := editState(env.stateFile(), func(s *state) string {
		if s.InitialDelivered || s.Instructions != nil || s.SourceRevision != nil {
			return ""
		}
		if initRev := strings.TrimSpace(os.Getenv("ORCA_INITIAL_INSTRUCTIONS_REVISION")); initRev != "" {
			s.InitialDelivered = true
			s.Instructions = &source
			s.SourceRevision = &rev
			if initRev == rev {
				return ""
			}
			return fmt.Sprintf(
				"プロジェクト指示が更新されたので、hook が今の全文を差し込みます（%s）。以前のものの代わりにこれに従ってください。\n\n%s",
				sourcePath,
				source,
			)
		}
		s.Instructions = &source
		s.SourceRevision = &rev
		s.InitialDelivered = true
		return initialIntro + source
	})
	return out
}

func digest(text string) string {
	value := sha256.Sum256([]byte(text))
	return hex.EncodeToString(value[:])
}

func sourceRevisionOrDigest(text string) string {
	if rev := sourceRevision(text); rev != "" {
		return rev
	}
	if text == "" {
		return ""
	}
	return "sha256:" + digest(text)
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

func cleanAbsPath(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return "", false
	}
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "." })
	prefix := "/"
	if strings.HasPrefix(path, "//") && !strings.HasPrefix(path, "///") {
		prefix = "//"
	}
	return prefix + strings.Join(parts, "/"), true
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
	target, valid := cleanAbsPath(stringValue(fields(source["instructions"])["path"]))
	if valid {
		if text, ok := readText(target); ok && text != "" {
			return &text, &target
		}
	}
	return nil, nil
}

func (env environment) restoreInstructions(event object, part int) string {
	if event["source"] != "compact" {
		return ""
	}
	text, source := registeredSource(env.stateFile())
	if text == nil && env.localProject {
		if body, p := env.projectSource(); body != "" && p != "" {
			text, source = &body, &p
		}
	}
	if text == nil {
		text = firstInstructions(event)
	}
	if part == 1 {
		restored, _ := editState(env.stateFile(), func(s *state) *string {
			return env.beginCompact(event, s, text, source)
		})
		if text == nil {
			text = restored
		}
	} else if text == nil {
		text, _ = editState(env.stateFile(), func(s *state) *string { return s.Instructions })
	}
	if text == nil || *text == "" {
		return ""
	}
	parts := instructionParts(*text)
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

func (env environment) trackedRoots(bases map[string]bool) map[string]bool {
	roots := maps.Clone(bases)
	if roots == nil {
		roots = make(map[string]bool)
	}
	if env.pluginRoot != "" {
		roots[env.pluginRoot] = true
	}
	if env.localSkillsRoot != "" {
		roots[env.localSkillsRoot] = true
	}
	return roots
}

func (env environment) beginCompact(event object, s *state, text, source *string) *string {
	bases := transcriptSkillBases(event, nil)
	for _, base := range s.SkillBases {
		bases[base] = true
	}
	roots := env.trackedRoots(bases)

	var files indexed[string]
	for _, path := range s.Files.keys {
		files.set(env.identity(path), path)
	}
	for _, path := range env.transcriptReads(event, roots, false, nil) {
		files.set(env.identity(path), path)
	}
	var sourceID identity
	if source != nil {
		sourceID = env.identity(realPath(*source, ""))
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
	if t := env.scanTranscript(event); t != nil {
		for _, path := range t.skills.keys {
			skills[path] = true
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
		body = *text
	}
	if revision := sourceRevisionOrDigest(body); revision != "" {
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
