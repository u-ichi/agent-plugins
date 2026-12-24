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

func (env environment) qualifiedSkill(name, path string) string {
	if name != "" && !strings.Contains(name, ":") {
		if full := env.pluginSkillName(env.identity(path), path); shortName(full) == name {
			return full
		}
	}
	return name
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
		if len(missingSkills(s.SkillNotice, restored)) < len(s.SkillNotice) {
			s.SkillNotice = nil
		}
	}
	if s != nil {
		for _, name := range s.SkillNotice {
			restored[name] = true
		}
		for _, path := range s.Files.keys {
			if filepath.Base(path) == "SKILL.md" && strings.HasPrefix(stringValue(s.Files.values[path]), notifiedPrefix) {
				restored[env.deriveSkillName(env.identity(path), path)] = true
			}
		}
	}
	if len(before) == 0 {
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
	var requested ledger
	for _, name := range before {
		if base := bases[name]; base != "" {
			name = env.qualifiedSkill(name, filepath.Join(base, "SKILL.md"))
			bases[name] = base
		}
		requested.set(name, nil)
	}
	missing := missingSkills(requested.keys, restored)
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
		if found && !inPluginTrash(base) {
			path := filepath.Join(base, "SKILL.md")
			if current := realPath(currentMarkdown(env.identity(path), path, manifests), ""); current != "" && !inPluginTrash(current) {
				paths[name] = current
				roots[filepath.Dir(current)] = true
			}
		}
	}
	if len(roots) > 0 && t != nil {
		for _, path := range env.transcriptReads(event, roots, true).recent {
			reads[path] = true
		}
	}
	missing = slices.DeleteFunc(missing, func(name string) bool { return reads[paths[name]] })
	if len(missing) == 0 {
		return skillNotice{}
	}
	const format = "会話が compact された後、前に呼んだ skill「%s」が付け直されていません。" +
		"Skill ツールで呼び直すか、対応する SKILL.md%s を Read で全文読んで、本文を読み込み直してください。"
	var known []string
	size := units(format)
	for i, name := range missing {
		size += units(name) + 1
		if paths[name] != "" {
			size += units(paths[name]) + 1
		}
		if size > limit {
			missing = missing[:i]
			break
		}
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
	return skillNotice{missing, fmt.Sprintf(format, strings.Join(missing, "、"), hint)}
}

type fileEntry struct {
	list *ledger
	key  string
}

func (env environment) track(index *indexed[fileEntry], list *ledger) {
	if list != nil {
		for _, path := range list.keys {
			if !inPluginTrash(path) {
				index.set(env.identity(path), fileEntry{list, path})
			}
		}
	}
}

func header(path string, index, total int, skill, continuation bool) string {
	if skill {
		detail := "付け直された本文の代わりに、これに従ってください。"
		if continuation {
			detail = "付け直された本文の続きです。"
		}
		return fmt.Sprintf("hook が skill の現在の本文を差し込みます（%d/%d、%s）。%sBase directory は %s です。\n\n",
			index, total, path, detail, filepath.Dir(path))
	}
	return fmt.Sprintf("hook が plugin の現在の Markdown を差し込みます（%d/%d、%s）。"+
		"前に読んだものの代わりに、これに従ってください。\n\n", index, total, path)
}

func (env environment) omittedNotice(s *state, t *transcript, reading string, manifests manifests, budget int) string {
	const prompt = "次の Markdown は直前の区間で読んでいません。使うときに Read で読み直してください。\n"
	var paths []string
	size := units(prompt)
	pending := s.Omitted
	s.Omitted = nil
	for i, key := range pending {
		id := env.identity(key)
		path := currentMarkdown(id, key, manifests)
		if path == reading {
			s.Omitted = append(s.Omitted, key)
			continue
		}
		if !isFile(path) || inPluginTrash(realPath(path, "")) {
			continue
		}
		if filepath.Base(path) == "SKILL.md" {
			body, _ := readText(path)
			if name, callable := env.callableSkillName(id, path, body, s); callable {
				if t == nil || !t.previousFiles[id] || t.files.values[id].path != "" ||
					t.attached[name] || slices.Contains(s.SkillNotice, name) {
					continue
				}
			}
		}
		size += units(path) + 1
		if size > budget {
			s.Omitted = append(s.Omitted, pending[i:]...)
			break
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return ""
	}
	return prompt + strings.Join(paths, "、")
}

func (env environment) inject(s *state, t *transcript, reading, context string) (string, bool) {
	var attached map[identity]observedRead
	var skills indexed[string]
	if t != nil {
		attached = t.files.values
		for _, path := range t.skills.keys {
			skills.set(env.identity(path), path)
		}
	}
	addedSkills := false
	if s.Compact != nil && s.SkillMD != nil {
		known := make(map[identity]bool)
		for _, path := range s.Files.keys {
			known[env.identity(path)] = true
		}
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
	if omitted := env.omittedNotice(s, t, reading, manifests, limit-units(context)-2); omitted != "" {
		if context != "" {
			context += "\n\n"
		}
		context += omitted
	}
	changed, deferred := addedSkills, false
	for _, id := range recorded.keys {
		entry := recorded.values[id]
		value := entry.list.values[entry.key]
		if value != nil && !(value == true && s.Compact != nil) {
			continue
		}
		skillPath, skill := skills.values[id]
		if entry.list == s.SkillMD && !skill && attached[id].path == "" {
			continue
		}
		path := currentMarkdown(id, entry.key, manifests)
		resolved := realPath(path, "")
		if inPluginTrash(resolved) {
			continue
		}
		if env.deferMarkdown(s, resolved, reading) {
			deferred = deferred || s.Sending != nil && s.Sending.Key == entry.key
			continue
		}
		content, ok := readText(path)
		if !ok {
			continue
		}
		version := digest(content)
		if filepath.Base(path) == "SKILL.md" {
			env.setSkillRendered(s, id, path, renderSkill(content, path))
		}
		if attached[id].version == version {
			entry.list.set(entry.key, version)
			changed = true
			continue
		}
		if entry.list == s.SkillMD && !skill {
			continue
		}
		notice := ""
		continuation := false
		if filepath.Base(path) == "SKILL.md" {
			name, callable := env.callableSkillName(id, path, content, s)
			name = env.qualifiedSkill(name, path)
			if callable && slices.ContainsFunc(s.SkillNotice, func(n string) bool { return sameSkillName(n, name) }) {
				entry.list.set(entry.key, notifiedPrefix+version)
				changed = true
				continue
			}
			if skill {
				rendered := renderSkill(content, path)
				prefix := skillPrefixLength(stringValue(t.skills.values[skillPath]), rendered, skillPlaceholder)
				if prefix == len(rendered) {
					entry.list.set(entry.key, version)
					changed = true
					continue
				}
				content = rendered
				if prefix > 0 {
					content, continuation = rendered[prefix:], true
				} else if callable {
					notice = fmt.Sprintf("会話が compact された後に付け直された skill「%s」は更新前の本文です。今の作業で使うときは Skill ツールで呼び直すか、%s を Read してください。", name, path)
				}
			} else if callable {
				notice = fmt.Sprintf("会話が compact された後、前に読んだ skill「%s」の全文は差し込みません。今の作業で使うときは Skill ツールで呼び直すか、%s を Read してください。", name, path)
			} else {
				content = expandSkillDir(content, path)
			}
			if skillPlaceholder.MatchString(content) {
				notice = fmt.Sprintf("%s を Read で読み直してください。", path)
				if callable {
					notice = fmt.Sprintf("Skill ツールで %s を呼び直して、本文の引数を展開してください。", path)
				}
			}
		}
		size := max(1, units(content))
		budget := limit - units(header(path, size, size, skill, continuation))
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
			text = header(path, index+1, len(parts), skill, continuation) + parts[index]
		}
		if context != "" {
			text = context + "\n\n" + text
			if units(text) > limit || strings.Count(text, "\n") >= chunkLines+10 {
				return context, changed
			}
		}
		context = text
		if index+1 < len(parts) {
			s.Sending = &progress{Key: entry.key, Path: path, Version: version, Next: index + 1}
			return context, changed
		}
		if notice == "" {
			entry.list.set(entry.key, version)
		} else {
			entry.list.set(entry.key, notifiedPrefix+version)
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
	if !isFile(filepath.Join(root, "project-dir")) &&
		(isFile(filepath.Join(root, "before-init.md")) || isFile(filepath.Join(root, "previous.md"))) {
		return "", ""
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
			version = digest(raw)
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
			if ok && digest(raw) == version {
				env.setSkillRendered(s, id, skill.path, renderSkill(raw, skill.path))
			} else {
				env.setSkillRendered(s, id, skill.path, strip(skill.body))
			}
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

func recoverInstructions(event object, s *state, delivered string) {
	if s.SourceRevision != nil || delivered == "" {
		return
	}
	first := firstInstructions(event)
	if first == nil {
		first = s.Instructions
	}
	if first == nil {
		return
	}
	line, initial := platformLine(*first)
	repo, _, managed := strings.Cut(sourceRevision(initial), "@")
	revision := sourceRevision(delivered)
	if !managed || !strings.HasPrefix(revision, repo+"@") {
		return
	}
	if line != "" {
		delivered = strings.TrimPrefix(delivered, line+"\n\n")
	}
	body := digest(withoutSourceSHA(delivered))
	s.SourceRevision, s.SourceBodyDigest = &revision, &body
}

func (env environment) recoverTranscript(event object, s *state, t *transcript) {
	recoverInstructions(event, s, t.instructions)
	s.SkillNotice = append(s.SkillNotice, t.notices...)
	var tracked indexed[fileEntry]
	env.track(&tracked, s.SkillMD)
	env.track(&tracked, s.Files)
	if s.Compact == nil {
		for _, path := range t.reads.previous {
			id := env.identity(path)
			if _, known := tracked.values[id]; !known && t.files.values[id].path == "" {
				s.Files.set(path, nil)
				tracked.set(id, fileEntry{s.Files, path})
			}
		}
	}
	for _, id := range t.files.keys {
		if id.account == "" {
			continue
		}
		read := t.files.values[id]
		entry, ok := tracked.values[id]
		if !ok {
			entry = fileEntry{s.Files, read.path}
		}
		if entry.list.values[entry.key] != nil {
			continue
		}
		entry.list.set(entry.key, read.version)
		if filepath.Base(read.path) == "SKILL.md" {
			env.setSkillRendered(s, id, read.path, read.rendered)
		}
	}
	for _, path := range t.skills.keys {
		id := env.identity(path)
		if id.account == "" {
			continue
		}
		if name := t.skillNames[path]; name != "" {
			if s.SkillPaths == nil {
				s.SkillPaths = make(map[string]string)
			}
			s.SkillPaths[name] = filepath.Dir(path)
		}
		if t.files.values[id].path != "" {
			continue
		}
		entry, ok := tracked.values[id]
		if !ok {
			if s.SkillMD == nil {
				s.SkillMD = new(ledger)
			}
			entry = fileEntry{s.SkillMD, path}
			entry.list.set(path, nil)
		}
		body := stringValue(t.skills.values[path])
		if entry.list.values[entry.key] != nil || strings.Contains(body, skillTruncation) {
			continue
		}
		rendered := strip(body)
		version := "rendered:" + digest(rendered)
		if raw, ok := readText(path); ok && skillMatches(body, raw, path) {
			rendered, version = renderSkill(raw, path), digest(raw)
		}
		entry.list.set(entry.key, version)
		env.setSkillRendered(s, id, path, rendered)
	}
	env.publish(s)
}

func (env environment) recoverLiveContext(event object, s *state) *transcript {
	hasTranscript := isFile(stringValue(event["transcript_path"]))
	recoverReads := env.projects && !s.RecoveredReads && hasTranscript
	var t *transcript
	if recoverReads || event["hook_event_name"] == "PreToolUse" {
		t = env.scanTranscript(event, recoverReads)
	}
	if !env.projects {
		return t
	}
	if recoverReads && t != nil {
		env.recoverTranscript(event, s, t)
		s.RecoveredReads = true
	}
	if postSkill(event) {
		return t
	}
	if hasTranscript {
		env.recoverLiveSkills(event, s)
	}
	for i := range s.PendingSkills {
		s.PendingSkills[i].Retries--
	}
	s.PendingSkills = slices.DeleteFunc(s.PendingSkills, func(p pendingSkill) bool { return p.Retries <= 0 })
	return t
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
		repo, _, _ := strings.Cut(revision, "@")
		if s.SourceRevision == nil || s.SourceBodyDigest == nil {
			previous := firstInstructions(event)
			if previous == nil {
				previous = s.Instructions
			}
			if s.SourceRevision == nil {
				initial := revision
				if previous != nil {
					_, instructions := platformLine(*previous)
					initial = sourceRevision(instructions)
				}
				s.SourceRevision = &initial
			}
			if *s.SourceRevision == revision {
				previous = &source
			}
			if s.SourceBodyDigest == nil && previous != nil && *previous != "" {
				prevDigest := digest(withoutSourceSHA(*previous))
				s.SourceBodyDigest = &prevDigest
			}
		}
		previousRepo, _, _ := strings.Cut(*s.SourceRevision, "@")
		foreign := repo != previousRepo
		if !foreign && (*s.SourceRevision != revision || s.SourceCursor != nil) {
			nextBodyDigest := digest(withoutSourceSHA(source))
			if s.SourceCursor == nil && s.SourceBodyDigest != nil && *s.SourceBodyDigest == nextBodyDigest {
				s.SourceRevision = &revision
			} else {
				return env.livePart(s, &s.SourceCursor, sourcePath, revision, source,
					instructionUpdate,
					"以前のものの代わりにこれに従ってください。", func() {
						s.SourceRevision = &revision
						s.SourceBodyDigest = &nextBodyDigest
					})
			}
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
		seenDigest := strings.TrimPrefix(seen, notifiedPrefix)
		if seenDigest == version && (s.MarkdownCursor == nil || s.MarkdownCursor.Path != path) {
			continue
		}
		isSkill := filepath.Base(path) == "SKILL.md"
		var rendered string
		if isSkill {
			rendered = renderSkill(body, path)
		}
		if isSkill && s.MarkdownCursor == nil {
			if prev := env.lookupSkillRendered(s, entry.key, seenDigest); prev != "" && prev == digest(rendered) {
				entry.list.set(entry.key, version)
				env.setSkillRendered(s, id, path, rendered)
				env.publish(s)
				continue
			}
		}
		label := valueOr(plugins[id.plugin], "version", "不明")
		skillName, callable := env.callableSkillName(id, path, body, s)
		if callable || skillPlaceholder.MatchString(rendered) && disableModelInvocation.MatchString(skillFrontmatter.FindString(body)) {
			if s.MarkdownCursor != nil && s.MarkdownCursor.Path == path {
				s.MarkdownCursor = nil
			}
			entry.list.set(entry.key, notifiedPrefix+version)
			env.setSkillRendered(s, id, path, rendered)
			env.publish(s)
			if !callable {
				return fmt.Sprintf("%s を Read で読み直してください。", path)
			}
			return fmt.Sprintf("plugin「%s」がバージョン %v に更新され、skill「%s」の本文が変わりました。今の作業で使うときは Skill ツールで呼び直すか、%s を Read してください。", id.plugin, label, skillName, path)
		}
		heading := fmt.Sprintf("hook が plugin「%s」の現在のバージョン %v の Markdown を差し込みます", id.plugin, label)
		detail := "前に読んだものの代わりに、これに従ってください。"
		if isSkill {
			detail += fmt.Sprintf("この skill の Base directory は %s です。", filepath.Dir(path))
		}
		return env.livePart(s, &s.MarkdownCursor, path, version, body, heading, detail, func() {
			entry.list.set(entry.key, version)
			if isSkill {
				env.setSkillRendered(s, id, path, rendered)
			}
		})
	}
	return ""
}

func (env environment) livePart(s *state, cursor **progress, path, version, body, heading, detail string, delivered func()) string {
	title := func(index, total int) string {
		return fmt.Sprintf("%s（%d/%d、%s）。%s\n\n", heading, index, total, path, detail)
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
	result, edited := editState(env.stateFile(), func(s *state) string {
		t := env.recoverLiveContext(event, s)
		if tool == "Skill" {
			reading = env.resolveSkillReading(s, stringValue(args["skill"]))
		}
		notice := env.checkSkills(event, t, s, reading)
		s.SkillNotice = append(s.SkillNotice, notice.key...)
		context, changed := env.inject(s, t, reading, notice.text)
		if changed {
			env.publish(s)
		}
		if context == "" {
			context = env.liveUpdates(event, s, reading)
		}
		return context
	})
	if !edited {
		return env.checkSkills(event, env.scanTranscript(event, false), nil, reading).text
	}
	return result
}
