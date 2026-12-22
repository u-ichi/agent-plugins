package instructionrefresh

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

func shortName(name string) string {
	return name[strings.LastIndexByte(name, ':')+1:]
}

func skillRestored(name string, restored map[string]bool, shortNames map[string]bool) bool {
	return restored[name] || restored[shortName(name)] || name == shortName(name) && shortNames[name]
}

func missingSkills(before []string, restored map[string]bool) []string {
	shortNames := make(map[string]bool)
	for name := range restored {
		shortNames[shortName(name)] = true
	}
	var missing []string
	qualified := make(map[string]bool)
	for _, name := range before {
		if !skillRestored(name, restored, shortNames) {
			missing = append(missing, name)
			if short := shortName(name); short != name {
				qualified[short] = true
			}
		}
	}
	return slices.DeleteFunc(missing, func(name string) bool { return qualified[name] })
}

type skillNotice struct {
	key  []string
	text string
}

func (env environment) checkSkills(event object, t *transcript, s *state, reading string) skillNotice {
	tool := stringValue(event["tool_name"])
	if tool == "Skill" || tool == "ToolSearch" {
		return skillNotice{}
	}
	var before []string
	restored := make(map[string]bool)
	if t != nil {
		before = t.before.keys
		for name := range t.attached {
			restored[name] = true
		}
		for _, name := range t.after.keys {
			restored[name] = true
		}
	} else if s != nil {
		before = s.Before.keys
		for _, name := range s.After.keys {
			restored[name] = true
		}
	}
	missing := missingSkills(before, restored)
	if len(missing) == 0 {
		return skillNotice{}
	}

	bases := make(map[string]string)
	if t != nil {
		transcriptSkillBases(event, bases)
	}
	reads := make(map[string]bool)
	if s != nil {
		for name, base := range s.SkillPaths {
			bases[name] = base
		}
		for _, path := range s.SkillReads {
			reads[path] = true
		}
	}
	paths := make(map[string]string)
	manifests := make(manifests)
	roots := make(map[string]bool)
	for _, name := range missing {
		base, found := bases[name]
		if !found {
			candidates := make(map[string]bool)
			for recorded, path := range bases {
				if recorded == name || recorded == shortName(name) || name == shortName(recorded) {
					candidates[path] = true
				}
			}
			if len(candidates) == 1 {
				for path := range candidates {
					base, found = path, true
				}
			}
		}
		if found {
			path := filepath.Join(base, "SKILL.md")
			if current := realPath(currentMarkdown(env.identity(path), path, manifests), ""); current != "" {
				paths[name] = current
				roots[filepath.Dir(current)] = true
			}
		}
	}
	if len(roots) > 0 && t != nil {
		for _, path := range env.transcriptReads(event, roots, afterCompact, nil) {
			reads[path] = true
		}
	}
	missing = slices.DeleteFunc(missing, func(name string) bool { return reads[paths[name]] })
	if len(missing) == 0 {
		return skillNotice{}
	}
	var known []string
	for _, name := range missing {
		if path := paths[name]; path != "" {
			if path == reading {
				return skillNotice{}
			}
			known = append(known, path)
		}
	}
	hint := ""
	if len(known) > 0 {
		hint = "（" + strings.Join(known, "、") + "）"
	}
	key := slices.Clone(missing)
	slices.Sort(key)
	return skillNotice{key, fmt.Sprintf(
		"会話が compact された後、前に呼んだ skill「%s」が付け直されていません。"+
			"今の作業で使うものだけ、Skill ツールで呼び直すか、対応する SKILL.md%s を Read で全文読んでください。",
		strings.Join(missing, "、"), hint)}
}

var invocationDisabled = regexp.MustCompile(`(?m)^disable-model-invocation:[ \t]*true\b`)

// callableSkill reports a SKILL.md that the Skill tool can load again.
func (env environment) callableSkill(id identity, path string) bool {
	parts := strings.Split(id.relative, "/")
	if id.account == "" || len(parts) != 3 || parts[0] != "skills" || parts[2] != "SKILL.md" {
		return false
	}
	text, ok := readText(currentMarkdown(id, path, make(manifests)))
	return ok && !invocationDisabled.MatchString(skillFrontmatter.FindString(text))
}

// notRestoredNotice names the files that were read before the compact and whose
// text is not put back, except those that the conversation holds anyway or that
// the notice about skills names.
func (env environment) notRestoredNotice(s *state, t *transcript, reading, skills string) string {
	attached := make(map[identity]bool)
	if t != nil {
		for _, path := range t.skills.keys {
			attached[env.identity(path)] = true
		}
	}
	manifests := make(manifests)
	var paths []string
	for _, path := range s.NotRestored {
		id := env.identity(path)
		current := currentMarkdown(id, path, manifests)
		content, ok := readText(current)
		if t != nil && t.files[id][content] {
			s.Files.set(path, env.keep(content))
		} else if ok && !attached[id] && realPath(current, "") != reading && !strings.Contains(skills, current) {
			paths = append(paths, current)
		}
	}
	if len(paths) == 0 {
		return ""
	}
	folder := filepath.Dir(paths[0])
	for _, path := range paths[1:] {
		for !beneath(path, folder) {
			folder = filepath.Dir(folder)
		}
	}
	for i, path := range paths {
		paths[i] = strings.TrimPrefix(path, folder+"/")
	}
	return fmt.Sprintf("会話が compact されたため、前に全文を読んだ次の Markdown の本文は会話に残っていません（%s の下）：%s。"+
		"今の作業で使うものだけ読み直してください。Skill ツールで呼べる skill は Skill ツールで、ほかは Read で読みます。",
		folder, strings.Join(paths, "、"))
}

type fileEntry struct {
	list *ledger
	key  string
}

func (env environment) track(index *indexed[fileEntry], list *ledger) {
	if list != nil {
		for _, path := range list.keys {
			index.set(env.identity(path), fileEntry{list, path})
		}
	}
}

// skillPart says how the text that is put in relates to the skill that Claude Code attached.
type skillPart int

const (
	notSkill skillPart = iota
	wholeSkill
	restOfSkill
	changesOfSkill
)

func header(path string, index, total int, part skillPart) string {
	if part != notSkill {
		what, detail := "現在の本文", "付け直された本文の代わりに、これに従ってください。"
		switch part {
		case restOfSkill:
			detail = "付け直された本文の続きです。"
		case changesOfSkill:
			what, detail = "変わった行", changesDetail
		}
		return fmt.Sprintf("hook が skill の%sを差し込みます（%d/%d、%s）。%sBase directory は %s です。\n\n",
			what, index, total, path, detail, filepath.Dir(path))
	}
	return fmt.Sprintf("hook が plugin の現在の Markdown を差し込みます（%d/%d、%s）。"+
		"前に読んだものの代わりに、これに従ってください。\n\n", index, total, path)
}

func (env environment) inject(s *state, t *transcript, reading string) (string, bool) {
	var attached map[identity]map[string]bool
	var skills indexed[string]
	if t != nil {
		attached = t.files
		for _, path := range t.skills.keys {
			skills.set(env.identity(path), path)
		}
	}
	addedSkills := false
	if s.Compact != nil && s.SkillMD != nil {
		known := make(map[identity]bool)
		for _, path := range s.SkillMD.keys {
			known[env.identity(path)] = true
		}
		if source := s.Compact.Instructions.Path; source != nil {
			known[env.identity(realPath(*source, ""))] = true
		}
		for _, id := range skills.keys {
			if !known[id] {
				s.SkillMD.set(skills.values[id], nil)
				addedSkills = true
			}
		}
	}
	var recorded indexed[fileEntry]
	env.track(&recorded, s.Files)
	env.track(&recorded, s.SkillMD)
	manifests := make(manifests)
	context := ""
	changed, deferred := addedSkills, false
	for _, id := range recorded.keys {
		entry := recorded.values[id]
		value := entry.list.values[entry.key]
		if value != nil && !(value == true && s.Compact != nil) {
			continue
		}
		skillPath, skill := skills.values[id]
		if entry.list == s.SkillMD && !skill && attached[id] == nil {
			continue
		}
		path := currentMarkdown(id, entry.key, manifests)
		if (reading != "" || len(s.PendingSkills) > 0) && env.deferMarkdown(s, realPath(path, ""), reading) {
			deferred = deferred || s.Sending != nil && s.Sending.Key == entry.key
			continue
		}
		content, ok := readText(path)
		if !ok {
			continue
		}
		version := digest(content)
		if attached[id][content] {
			entry.list.set(entry.key, env.keep(content))
			changed = true
			continue
		}
		if entry.list == s.SkillMD && !skill {
			continue
		}
		notice := ""
		part := notSkill
		raw := content
		if filepath.Base(path) == "SKILL.md" {
			if skill {
				part = wholeSkill
				content = renderSkill(content, path)
				body := stringValue(t.skills.values[skillPath])
				prefix := skillPrefixLength(body, content, skillPlaceholder)
				if prefix == len(content) {
					entry.list.set(entry.key, env.keep(raw))
					changed = true
					continue
				}
				if prefix >= 0 {
					content, part = content[prefix:], restOfSkill
				} else if !strings.Contains(body, skillTruncation) && !skillPlaceholder.MatchString(content) {
					body = skillArguments.ReplaceAllString(strip(body), "")
					if lines, ok := changedLines(body, content); ok && lines != "" {
						content, part = lines, changesOfSkill
					}
				}
			} else {
				content = expandSkillDir(content, path)
			}
			if skillPlaceholder.MatchString(content) {
				notice = fmt.Sprintf("Skill ツールで %s を呼び直して、本文の引数を展開してください。", path)
			}
		}
		size := max(1, units(content))
		budget := limit - units(header(path, size, size, part))
		if budget < 2 {
			continue
		}
		var parts []string
		if notice != "" {
			parts = []string{notice}
		} else {
			parts = chunks(content, budget)
		}
		index := 0
		if cursor := s.Sending; cursor != nil && cursor.Key == entry.key && cursor.Version == version &&
			(cursor.Path == path || cursor.Path == "" && entry.key == path) && cursor.Next >= 0 && cursor.Next < len(parts) {
			index = cursor.Next
		}
		text := notice
		if text == "" {
			text = header(path, index+1, len(parts), part) + parts[index]
		}
		if context != "" {
			text = context + "\n\n" + text
			if units(text) > limit || strings.Count(text, "\n") >= chunkLines+10 {
				break
			}
		}
		context = text
		if index+1 < len(parts) {
			s.Sending = &progress{Key: entry.key, Path: path, Version: version, Next: index + 1}
			return context, changed
		}
		if notice == "" {
			entry.list.set(entry.key, env.keep(raw))
		} else if skill {
			entry.list.set(entry.key, "")
		} else {
			entry.list.set(entry.key, false)
		}
		changed = true
	}
	if !deferred {
		s.Sending = nil
	}
	return context, changed
}

var revisionPattern = regexp.MustCompile(`(?m)^原文: ([^/[:space:]\p{Z}\x{0085}\x{001c}-\x{001f}@]+/[^/[:space:]\p{Z}\x{0085}\x{001c}-\x{001f}@]+@([0-9a-fA-F]+))`)

func sourceRevision(text string) string {
	revision := ""
	for _, match := range revisionPattern.FindAllStringSubmatch(text, -1) {
		if len(match[2]) >= 7 && len(match[2]) <= 40 {
			revision = match[1]
		}
	}
	return revision
}

func (env environment) projectSource() (string, string) {
	if text, path := registeredSource(env.stateFile()); path != nil {
		return *text, *path
	}
	root, set := os.LookupEnv("PROJECTS_CORE_DIR")
	if !set {
		root = "/mnt/project-files/projects-core"
	}
	path := filepath.Join(root, "current.md")
	if text, ok := readText(path); ok {
		return text, path
	}
	return "", ""
}

func (env environment) recoverLiveSkills(event object, s *state) {
	if s.SkillTranscriptRows != nil && len(s.PendingSkills) == 0 {
		return
	}
	after := 0
	if s.SkillTranscriptRows != nil {
		after = *s.SkillTranscriptRows
	}
	skills, foundBases, rows := transcriptSkills(event, after)
	s.SkillTranscriptRows = &rows
	if len(foundBases) > 0 {
		bases := make(map[string]bool)
		for _, base := range s.SkillBases {
			bases[base] = true
		}
		for _, base := range foundBases {
			bases[base] = true
		}
		s.SkillBases = sortedKeys(bases)
	}
	if len(skills) == 0 {
		return
	}
	var existing indexed[fileEntry]
	env.track(&existing, s.SkillMD)
	env.track(&existing, s.LiveSkills)
	env.track(&existing, s.Files)
	manifests := make(manifests)
	for _, skill := range skills {
		if i := slices.IndexFunc(s.PendingSkills, func(p pendingSkill) bool {
			if p.ID != "" && skill.id != "" {
				return p.ID == skill.id
			}
			return sameSkillName(p.Name, skill.name)
		}); i >= 0 {
			s.PendingSkills = slices.Delete(s.PendingSkills, i, i+1)
		}
		if skill.name != "" {
			if s.SkillPaths == nil {
				s.SkillPaths = make(map[string]string)
			}
			s.SkillPaths[skill.name] = skill.base
		}
		id := env.identity(skill.path)
		if id.account == "" {
			continue
		}
		currentPath := currentMarkdown(id, skill.path, manifests)
		currentRaw, hasCurrent := readText(currentPath)
		currentVersion := ""
		if hasCurrent {
			currentVersion = digest(currentRaw)
		}
		raw, ok := currentRaw, hasCurrent
		if skill.path != currentPath {
			raw, ok = readText(skill.path)
		}
		var version string
		if ok && skillMatches(skill.body, raw, skill.path) {
			version = env.keep(raw)
		} else {
			version = "rendered:" + digest(skill.body)
			if hasCurrent && skill.path != currentPath {
				rendered := renderSkill(currentRaw, currentPath)
				if skillPrefixLength(skill.body, rendered, skillPlaceholder) == len(rendered) {
					version = currentVersion
				}
			}
		}
		if currentVersion != "" && version == currentVersion {
			env.rememberDelivery(s, currentPath, version, true)
			existing.set(id, fileEntry{s.LiveSkills, currentPath})
		} else if _, tracked := existing.values[id]; !tracked {
			if s.LiveSkills == nil {
				s.LiveSkills = new(ledger)
			}
			s.LiveSkills.set(skill.path, version)
			existing.set(id, fileEntry{s.LiveSkills, skill.path})
		}
	}
}

func sameSkillName(a, b string) bool {
	return a == b || a == shortName(b) || b == shortName(a)
}

func resolveSkillBase(s *state, requested string) string {
	if requested == "" || s == nil || len(s.SkillPaths) == 0 {
		return ""
	}
	base := s.SkillPaths[requested]
	if base == "" {
		for recorded, candidate := range s.SkillPaths {
			if sameSkillName(recorded, requested) {
				if base != "" && base != candidate {
					return ""
				}
				base = candidate
			}
		}
	}
	return base
}

func (env environment) resolveSkillReading(s *state, requested string) string {
	base := resolveSkillBase(s, requested)
	if base == "" {
		return ""
	}
	path := filepath.Join(base, "SKILL.md")
	return realPath(currentMarkdown(env.identity(path), path, make(manifests)), "")
}

func (env environment) deferMarkdown(s *state, path, reading string) bool {
	if path == reading && reading != "" {
		return true
	}
	if filepath.Base(path) != "SKILL.md" {
		return false
	}
	id := env.identity(path)
	for _, pending := range s.PendingSkills {
		if base := resolveSkillBase(s, pending.Name); base != "" {
			if env.identity(filepath.Join(base, "SKILL.md")) == id {
				return true
			}
		} else if id.account != "" {
			name := filepath.Base(filepath.Dir(path))
			if pending.Name == name || pending.Name == id.plugin+":"+name {
				return true
			}
		}
	}
	return false
}

func postSkill(event object) bool {
	return event["hook_event_name"] == "PostToolUse" && event["tool_name"] == "Skill"
}

func (env environment) recoverLiveContext(event object, s *state) {
	if !env.projects {
		return
	}
	hasTranscript := isFile(stringValue(event["transcript_path"]))
	if !s.RecoveredReads && hasTranscript {
		var observed indexed[observedRead]
		env.transcriptReads(event, map[string]bool{env.syncedRoot: true}, currentWindow, &observed)
		known := make(map[identity]bool)
		for _, path := range s.Files.keys {
			known[env.identity(path)] = true
		}
		for _, id := range observed.keys {
			if !known[id] {
				read := observed.values[id]
				s.Files.set(read.path, read.version)
			}
		}
		s.RecoveredReads = true
	}
	if postSkill(event) {
		return
	}
	if hasTranscript {
		env.recoverLiveSkills(event, s)
	}
	for i := range s.PendingSkills {
		s.PendingSkills[i].Retries--
	}
	s.PendingSkills = slices.DeleteFunc(s.PendingSkills, func(p pendingSkill) bool { return p.Retries <= 0 })
}

func (env environment) liveUpdates(event object, s *state, reading string) string {
	if !env.projects {
		return ""
	}
	if postSkill(event) && !failed(fields(event["tool_response"])) {
		reading = env.resolveSkillReading(s, stringValue(fields(event["tool_input"])["skill"]))
	}
	source, sourcePath := env.projectSource()
	if revision := sourceRevision(source); revision != "" {
		if s.SourceRevision == nil {
			previous := firstInstructions(event)
			if previous == nil || *previous == "" {
				previous = s.Instructions
			}
			initial := revision
			if previous != nil {
				_, instructions := platformLine(*previous)
				if old := sourceRevision(instructions); old != "" {
					initial = old
					s.SourceVersion = env.keep(instructions)
				}
			}
			s.SourceRevision = &initial
		}
		if *s.SourceRevision != revision || s.SourceCursor != nil {
			body, heading := source, "プロジェクト指示が更新されたので、hook が今の全文を差し込みます"
			detail := "以前のものの代わりにこれに従ってください。"
			if old, ok := env.kept(s.SourceVersion); ok {
				if lines, ok := changedLines(revisionPattern.ReplaceAllString(old, ""), revisionPattern.ReplaceAllString(source, "")); ok {
					body, heading, detail = lines, "プロジェクト指示が更新されたので、hook が変わった行だけを差し込みます", changesDetail
				}
			}
			return env.livePart(s, &s.SourceCursor, sourcePath, revision, body, heading, detail, func() {
				s.SourceRevision = &revision
				s.SourceVersion = env.keep(source)
			})
		}
	}

	var tracked indexed[fileEntry]
	env.track(&tracked, s.SkillMD)
	env.track(&tracked, s.LiveSkills)
	env.track(&tracked, s.Files)
	manifests := make(manifests)
	for _, id := range tracked.keys {
		entry := tracked.values[id]
		seen := stringValue(entry.list.values[entry.key])
		if id.account == "" || seen == "" {
			continue
		}
		plugins := manifests.plugins(id.account)
		folder := manifestFolder(id, plugins)
		if folder == "" {
			continue
		}
		path := filepath.Join(folder, id.relative)
		if env.deferMarkdown(s, path, reading) || realPath(path, "") != path || path == sourcePath {
			continue
		}
		body, ok := readText(path)
		if !ok {
			continue
		}
		version := digest(body)
		if seen == version && (s.MarkdownCursor == nil || s.MarkdownCursor.Path != path) {
			continue
		}
		label := valueOr(plugins[id.plugin], "version", "不明")
		heading := fmt.Sprintf("hook が plugin「%s」の現在のバージョン %v の Markdown を差し込みます", id.plugin, label)
		detail := "前に読んだものの代わりに、これに従ってください。"
		shown := body
		if old, ok := env.kept(seen); ok {
			after := body
			if filepath.Base(path) == "SKILL.md" {
				old, after = skillFrontmatter.ReplaceAllString(old, ""), skillFrontmatter.ReplaceAllString(body, "")
			}
			if lines, ok := changedLines(old, after); ok {
				shown, detail = lines, changesDetail
				heading = fmt.Sprintf("hook が plugin「%s」の現在のバージョン %v の Markdown の変わった行だけを差し込みます", id.plugin, label)
			}
		}
		if filepath.Base(path) == "SKILL.md" {
			detail += fmt.Sprintf("この skill の Base directory は %s です。", filepath.Dir(path))
		}
		if text := env.livePart(s, &s.MarkdownCursor, path, version, shown, heading, detail, func() {
			entry.list.set(entry.key, env.keep(body))
		}); text != "" {
			return text
		}
	}
	return ""
}

func (env environment) livePart(s *state, cursor **progress, path, version, body, heading, detail string, delivered func()) string {
	title := func(index, total int) string {
		return fmt.Sprintf("%s（%d/%d、%s）。%s\n\n", heading, index, total, path, detail)
	}
	if body == "" {
		*cursor = nil
		delivered()
		env.publish(s)
		return ""
	}
	size := max(1, units(body))
	budget := min(7000, limit-units(title(size, size)))
	if budget < 2 {
		return ""
	}
	parts := chunks(body, budget)
	index := 0
	if current := *cursor; current != nil && current.Path == path && current.Version == version &&
		current.Next >= 0 && current.Next < len(parts) {
		index = current.Next
	}
	if index+1 < len(parts) {
		*cursor = &progress{Path: path, Version: version, Next: index + 1}
	} else {
		*cursor = nil
		delivered()
		env.publish(s)
	}
	return title(index+1, len(parts)) + parts[index]
}

func (env environment) preToolUse(event object) string {
	t := env.scanTranscript(event)
	tool, ok := event["tool_name"]
	if !ok {
		return ""
	}
	args, cwd := fields(event["tool_input"]), stringValue(event["cwd"])
	reading := ""
	switch tool {
	case "Read":
		reading = wholeRead(args, nil, cwd)
	case "Bash":
		_, cat := bashOutput(object{"stdout": ""}, stringValue(args["command"]), cwd)
		if filepath.Base(cat) == "SKILL.md" {
			reading = cat
		}
	}
	text, edited := editState(env.stateFile(), func(s *state) string {
		env.recoverLiveContext(event, s)
		activeReading := reading
		if tool == "Skill" && activeReading == "" {
			activeReading = env.resolveSkillReading(s, stringValue(args["skill"]))
		}
		skills := env.checkSkills(event, t, s, activeReading)
		if slices.Equal(s.SkillNotice, skills.key) {
			skills.text = ""
		}
		notice := join(env.notRestoredNotice(s, t, activeReading, skills.text), skills.text)
		context, changed := env.inject(s, t, activeReading)
		if changed {
			env.publish(s)
		}
		if context == "" {
			context = env.liveUpdates(event, s, activeReading)
		}
		both := join(context, notice)
		if context != "" && units(both) > contextLimit {
			return context // the notice waits for the next call
		}
		s.NotRestored = nil
		if skills.text != "" {
			s.SkillNotice = skills.key
		}
		return both
	})
	if !edited {
		return env.checkSkills(event, t, nil, reading).text
	}
	return text
}

func join(first, second string) string {
	if first == "" || second == "" {
		return first + second
	}
	return first + "\n\n" + second
}
