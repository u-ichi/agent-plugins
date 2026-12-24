package instructionrefresh

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func wholeRead(args, result object, cwd string) string {
	file := fields(result["file"])
	if truth(result["file"]) && file == nil || truth(file["truncatedByTokenCap"]) {
		return ""
	}
	if _, exists := args["offset"]; exists {
		return ""
	}
	if _, exists := args["limit"]; exists {
		return ""
	}
	if total, ok := integer(file["totalLines"]); ok {
		start, _ := numberValue(file["startLine"])
		count, ok := integer(file["numLines"])
		if start != 1 || !ok || count < total {
			return ""
		}
	}
	for _, candidate := range []any{args["file_path"], file["filePath"], file["file_path"], result["file_path"], result["filePath"]} {
		if truth(candidate) {
			if path, ok := candidate.(string); ok {
				return realPath(path, cwd)
			}
			return ""
		}
	}
	return ""
}

func bashOutput(response object, command, cwd string) (string, string) {
	for _, flag := range []string{"persistedOutputPath", "persistedOutputSize", "stdoutTruncated", "outputTruncated",
		"isTruncated", "truncated", "truncatedByTokenCap", "interrupted"} {
		if truth(response[flag]) {
			return "", ""
		}
	}
	stdout, ok := response["stdout"].(string)
	if !ok {
		return "", ""
	}
	if strings.Contains(strip(command), "\n") {
		return stdout, ""
	}
	words := shellWords(command)
	if len(words) == 0 || !slices.Contains([]string{"cat", "/bin/cat", "/usr/bin/cat"}, words[0]) {
		return stdout, ""
	}
	args := words[1:]
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 1 && !strings.HasPrefix(args[0], "-") && !strings.ContainsAny(args[0], "$`*?[") {
		return stdout, realPath(args[0], cwd)
	}
	return stdout, ""
}

func shellWords(command string) []string {
	var words []string
	var word strings.Builder
	var quote byte
	started := false
	flush := func() {
		if started {
			words = append(words, word.String())
			word.Reset()
			started = false
		}
	}
	const punctuation = "();<>|&"
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' {
				i++
				if i == len(command) {
					return nil
				}
				if command[i] != '"' && command[i] != '\\' {
					word.WriteByte('\\')
				}
				word.WriteByte(command[i])
			} else {
				word.WriteByte(c)
			}
		case c == '#':
			flush()
			if end := strings.IndexByte(command[i:], '\n'); end >= 0 {
				i += end
			} else {
				return words
			}
		case strings.ContainsRune(" \t\r\n", rune(c)):
			flush()
		case strings.ContainsRune(punctuation, rune(c)):
			flush()
			start := i
			for i+1 < len(command) && strings.ContainsRune(punctuation, rune(command[i+1])) {
				i++
			}
			words = append(words, command[start:i+1])
		case c == '"' || c == '\'':
			started, quote = true, c
		case c == '\\':
			i++
			if i == len(command) {
				return nil
			}
			started = true
			word.WriteByte(command[i])
		default:
			started = true
			word.WriteByte(c)
		}
	}
	if quote != 0 {
		return nil
	}
	flush()
	return words
}

func recordBash(command, stdout, cat, cwd string, roots map[string]bool, syncedCat bool) []string {
	output := strings.TrimRight(stdout, "\n")
	if !syncedCat && utf8.RuneCountInString(output) < 200 {
		return nil
	}
	if cat != "" {
		if markdownPath(cat, roots) {
			return []string{cat}
		}
		return nil
	}

	named := make(map[string]bool)
	for _, word := range shellWords(command) {
		if strings.HasSuffix(word, ".md") {
			if path := realPath(word, cwd); markdownPath(path, roots) {
				named[path] = true
			}
		}
	}
	candidates := make(map[string]bool)
	for path := range named {
		candidates[path] = true
	}
	for root := range roots {
		filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() && inPluginTrash(path) {
				return filepath.SkipDir
			}
			if err == nil && !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
				if path := realPath(path, ""); markdownPath(path, roots) {
					candidates[path] = true
				}
			}
			return nil
		})
	}
	paths := sortedKeys(candidates)
	surrounded := "\n" + output + "\n"
	groups := make(map[string][]string)
	var texts []string
	for _, path := range paths {
		if content, ok := readText(path); ok && utf8.RuneCountInString(content) >= 200 {
			if text := strings.TrimRight(content, "\n"); text != "" && strings.Contains(surrounded, "\n"+text+"\n") {
				if _, exists := groups[text]; !exists {
					texts = append(texts, text)
				}
				groups[text] = append(groups[text], path)
			}
		}
	}
	var matched []string
	for _, text := range texts {
		group := groups[text]
		for _, path := range group {
			if len(group) == 1 || named[path] || namesPath(command, path) {
				matched = append(matched, path)
			}
		}
	}
	return matched
}

func namesPath(command, path string) bool {
	partOfPath := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune("_./-", r)
	}
	for offset := 0; offset <= len(command); {
		index := strings.Index(command[offset:], path)
		if index < 0 {
			break
		}
		start := offset + index
		end := start + len(path)
		before, _ := utf8.DecodeLastRuneInString(command[:start])
		after, _ := utf8.DecodeRuneInString(command[end:])
		if !partOfPath(before) && !partOfPath(after) {
			return true
		}
		offset = start + 1
	}
	return false
}

func catContent(path, stdout string) string {
	if raw, ok := readText(path); ok && strings.TrimRight(raw, "\n") == strings.TrimRight(stdout, "\n") {
		return raw
	}
	return stdout
}

func (env environment) markDelivered(s *state, path string, shown any, skillBody *string) {
	text, ok := shown.(string)
	if !ok {
		text, ok = readText(path)
	}
	version := ""
	if ok && (skillBody == nil || skillMatches(*skillBody, text, path)) {
		version = digest(text)
	}
	env.rememberDelivery(s, path, version, skillBody != nil)
}

func (env environment) rememberDelivery(s *state, path, version string, skill bool) {
	id := env.identity(path)
	s.Omitted = slices.DeleteFunc(s.Omitted, func(key string) bool { return env.identity(key) == id })
	liveSkill := skill && version != "" && env.projects && id.account != ""
	if liveSkill && s.LiveSkills == nil {
		s.LiveSkills = new(ledger)
	}
	if s.MarkdownCursor != nil && s.MarkdownCursor.Path == path {
		s.MarkdownCursor = nil
	}
	for _, list := range []*ledger{s.Files, s.SkillMD, s.LiveSkills} {
		if list == nil || list == s.LiveSkills && skill && !liveSkill {
			continue
		}
		var matching []string
		for _, old := range list.keys {
			if env.identity(old) == id {
				matching = append(matching, old)
			}
		}
		if len(matching) == 0 && !(list == s.Files && !skill || list == s.LiveSkills && liveSkill) {
			continue
		}
		for _, old := range matching {
			list.remove(old)
			if s.Sending != nil && s.Sending.Key == old {
				s.Sending = nil
			}
		}
		list.set(path, version)
	}
	if filepath.Base(path) == "SKILL.md" && version != "" && !strings.HasPrefix(version, notifiedPrefix) {
		if raw, ok := readText(path); ok {
			env.setSkillRendered(s, id, path, renderSkill(raw, path))
		}
	}
	env.publish(s)
}

func skillMatches(body, text, path string) bool {
	rendered := renderSkill(text, path)
	return skillPrefixLength(body, rendered, skillExpansion) == len(rendered)
}

const skillRecoveryRetries = 8

func (env environment) recordSkill(event, args object, response any) {
	requested := stringValue(args["skill"])
	if requested == "" {
		return
	}
	name := stringValue(fields(response)["commandName"])
	if name == "" || !strings.Contains(name, ":") && strings.Contains(requested, ":") {
		name = requested
	}
	content := response
	if result := fields(response); result != nil {
		content = valueOr(result, "content", result["text"])
	}
	editState(env.stateFile(), func(s *state) struct{} {
		s.After.set(name, nil)
		bases := make(map[string]bool)
		for _, base := range s.SkillBases {
			bases[base] = true
		}
		delivered := false
		for _, text := range textBlocks(content) {
			line, body, _ := strings.Cut(text, "\n")
			for _, base := range skillBases(line, stringValue(event["cwd"])) {
				bases[base] = true
				if s.SkillPaths == nil {
					s.SkillPaths = make(map[string]string)
				}
				s.SkillPaths[name] = base
				env.markDelivered(s, filepath.Join(base, "SKILL.md"), nil, &body)
				delivered = true
			}
		}
		if !delivered && env.projects {
			id := stringValue(event["tool_use_id"])
			if !slices.ContainsFunc(s.PendingSkills, func(p pendingSkill) bool {
				return p.ID == id && p.Name == name
			}) {
				s.PendingSkills = append(s.PendingSkills, pendingSkill{id, name, skillRecoveryRetries})
			}
		}
		s.SkillBases = sortedKeys(bases)
		return struct{}{}
	})
}

func (env environment) recordTool(event object) {
	tool, args, response := stringValue(event["tool_name"]), fields(event["tool_input"]), event["tool_response"]
	result := fields(response)
	if failed(result) {
		return
	}
	if tool == "Skill" {
		env.recordSkill(event, args, response)
		return
	}
	if tool != "Read" && tool != "Bash" {
		return
	}
	editState(env.stateFile(), func(s *state) struct{} {
		env.recordMarkdown(event, s, tool, args, result)
		return struct{}{}
	})
}

func (env environment) recordMarkdown(event object, s *state, tool string, args, result object) {
	roots := transcriptSkillBases(event, nil)
	roots[env.pluginRoot] = true
	for _, base := range s.SkillBases {
		roots[base] = true
	}
	cwd := stringValue(event["cwd"])
	manifests := make(manifests)
	if tool == "Read" {
		path := wholeRead(args, result, cwd)
		if !markdownPath(path, roots) {
			return
		}
		file := fields(result["file"])
		if _, ok := integer(file["totalLines"]); ok && s.Compact != nil && filepath.Base(path) == "SKILL.md" {
			addSkillRead(s, path)
		}
		_, hasContent := file["content"].(string)
		id := env.identity(path)
		if (isFile(path) || hasContent) && (s.Compact == nil || env.projects && id.account != "" ||
			realPath(currentMarkdown(id, path, manifests), "") == path) {
			addEpochRead(s, path)
			env.markDelivered(s, path, file["content"], nil)
		}
		return
	}

	command := stringValue(args["command"])
	stdout, cat := bashOutput(result, command, cwd)
	if markdownPath(cat, roots) {
		if env.projects {
			stdout = catContent(cat, stdout)
		}
		if s.Compact != nil && filepath.Base(cat) == "SKILL.md" {
			addSkillRead(s, cat)
			if realPath(currentMarkdown(env.identity(cat), cat, manifests), "") == cat {
				addEpochRead(s, cat)
				env.markDelivered(s, cat, stdout, nil)
			}
			return
		}
	}
	for _, path := range recordBash(command, stdout, cat, cwd, roots, env.projects && env.identity(cat).account != "") {
		var shown any
		if path == cat {
			shown = stdout
		}
		addEpochRead(s, path)
		env.markDelivered(s, path, shown, nil)
	}
}

func addEpochRead(s *state, path string) {
	if s.Compact != nil && !slices.Contains(s.EpochReads, path) {
		s.EpochReads = append(s.EpochReads, path)
	}
}

func addSkillRead(s *state, path string) {
	if !slices.Contains(s.SkillReads, path) {
		s.SkillReads = append(s.SkillReads, path)
	}
}

func sortedKeys[V any](set map[string]V) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
