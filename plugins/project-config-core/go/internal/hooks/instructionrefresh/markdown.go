package instructionrefresh

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"projectconfigcore/internal/binding"
)

const limit = 9000
const chunkLines = 180

type environment struct {
	stateFile       func() string
	projects        bool
	claudeProjects  bool
	localProject    bool
	pluginRoot      string
	syncedRoot      string
	localSkillsRoot string
	worktreeBinding *binding.WorktreeBinding
}

func isSpace(r rune) bool {
	return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f'
}

func strip(text string) string {
	return strings.TrimFunc(text, isSpace)
}

func readText(path string) (string, bool) {
	data, err := os.ReadFile(path)
	return string(data), err == nil && utf8.Valid(data)
}

func homeDirectory() string {
	if home, exists := os.LookupEnv("HOME"); exists {
		if home == "" {
			return "/"
		}
		return home
	}
	if u, err := user.LookupId(fmt.Sprint(os.Getuid())); err == nil {
		return u.HomeDir
	}
	return ""
}

func realPath(path, cwd string) string {
	if strings.ContainsRune(path, 0) || strings.ContainsRune(cwd, 0) {
		return ""
	}
	if strings.HasPrefix(path, "~") {
		first, rest, _ := strings.Cut(path, "/")
		var home string
		if first == "~" {
			home = homeDirectory()
		} else if u, err := user.Lookup(first[1:]); err == nil {
			home = u.HomeDir
		}
		if home == "" {
			return ""
		}
		path = home + "/" + rest
	}
	if !filepath.IsAbs(path) {
		if !filepath.IsAbs(cwd) {
			base, err := os.Getwd()
			if err != nil {
				return ""
			}
			cwd = base + "/" + cwd
		}
		path = cwd + "/" + path
	}

	resolved := "/"
	remaining := strings.Split(path, "/")
	links := 0
	for len(remaining) > 0 {
		part := remaining[0]
		remaining = remaining[1:]
		switch part {
		case "", ".":
		case "..":
			resolved = filepath.Dir(resolved)
		default:
			next := filepath.Join(resolved, part)
			link, err := os.Readlink(next)
			if err != nil {
				resolved = next
				continue
			}
			links++
			if links > 40 {
				return ""
			}
			if filepath.IsAbs(link) {
				resolved = "/"
			}
			remaining = append(strings.Split(link, "/"), remaining...)
		}
	}
	return resolved
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func beneath(path, root string) bool {
	return root != "" && strings.HasPrefix(path, strings.TrimRight(root, "/")+"/")
}

func markdownPath(path string, roots map[string]bool) bool {
	if filepath.Ext(path) != ".md" || filepath.Base(path) == ".md" {
		return false
	}
	for root := range roots {
		if beneath(path, root) {
			return true
		}
	}
	return false
}

type identity struct {
	recorded string
	account  string
	plugin   string
	relative string
}

var generationSuffix = regexp.MustCompile(`~g(?:[2-9]|[1-9][0-9]+)$`)

func (env environment) identity(path string) identity {
	if beneath(path, env.syncedRoot) {
		parts := strings.SplitN(strings.TrimPrefix(path, env.syncedRoot+"/"), "/", 3)
		if len(parts) == 3 {
			return identity{account: filepath.Join(env.syncedRoot, parts[0]),
				plugin: generationSuffix.ReplaceAllString(parts[1], ""), relative: parts[2]}
		}
	}
	return identity{recorded: path}
}

type manifests map[string]map[string]object

func (m manifests) plugins(account string) map[string]object {
	if plugins, exists := m[account]; exists {
		return plugins
	}
	plugins := make(map[string]object)
	if data, ok := readText(filepath.Join(account, "manifest.json")); ok {
		var manifest object
		if decode([]byte(data), &manifest) == nil {
			for _, entry := range array(manifest["plugins"]) {
				if name, ok := fields(entry)["name"].(string); ok {
					plugins[name] = fields(entry)
				}
			}
		}
	}
	m[account] = plugins
	return plugins
}

func manifestFolder(id identity, plugins map[string]object) string {
	entry, ok := plugins[id.plugin]
	if !ok {
		return ""
	}
	folder := id.plugin
	if value, exists := entry["generation"]; exists {
		generation, ok := integer(value)
		if !ok || generation < 1 {
			return ""
		}
		if generation > 1 {
			folder = fmt.Sprintf("%s~g%d", folder, generation)
		}
	}
	return filepath.Join(id.account, folder)
}

func currentMarkdown(id identity, path string, manifests manifests) string {
	if id.account != "" {
		folder := manifestFolder(id, manifests.plugins(id.account))
		if info, err := os.Stat(folder); err == nil && info.IsDir() {
			return filepath.Join(folder, id.relative)
		}
	}
	return path
}

func units(text string) int {
	length := 0
	for _, r := range text {
		length++
		if r > 0xffff {
			length++
		}
	}
	return length
}

func lines(text string) []string {
	var result []string
	start := 0
	for offset := 0; offset < len(text); {
		r, size := utf8.DecodeRuneInString(text[offset:])
		offset += size
		switch r {
		case '\r':
			if offset < len(text) && text[offset] == '\n' {
				offset++
			}
			fallthrough
		case '\n', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
			result = append(result, text[start:offset])
			start = offset
		}
	}
	if start < len(text) {
		result = append(result, text[start:])
	}
	return result
}

func cutUnits(text string, budget int) int {
	for i, r := range text {
		budget--
		if r > 0xffff {
			budget--
		}
		if budget < 0 {
			return i
		}
	}
	return len(text)
}

func chunks(text string, budget int) []string {
	var parts []string
	start, end, length, count := 0, 0, 0, 0
	for _, line := range lines(text) {
		size := units(line)
		for size > budget {
			if start < end {
				parts = append(parts, text[start:end])
			}
			prefix := cutUnits(line, budget)
			parts = append(parts, line[:prefix])
			size -= units(line[:prefix])
			line = line[prefix:]
			end += prefix
			start, length, count = end, 0, 0
		}
		if count > 0 && (length+size > budget || count >= chunkLines) {
			parts = append(parts, text[start:end])
			start, length, count = end, 0, 0
		}
		end += len(line)
		length += size
		count++
	}
	if count > 0 || len(parts) == 0 {
		parts = append(parts, text[start:end])
	}
	return parts
}

var skillFrontmatter = regexp.MustCompile(`(?ms)\A---[\t\v\f\r\p{Z}\x{0085}\x{001c}-\x{001f}]*\n.*?^---[\t\v\f\r\p{Z}\x{0085}\x{001c}-\x{001f}]*(?:\n|\z)`)
var skillPlaceholder = regexp.MustCompile(`\$ARGUMENTS(?:\[\p{Nd}+\])?|\$\p{Nd}+|\$\{[A-Za-z_][A-Za-z_0-9]*\}`)
var skillExpansion = regexp.MustCompile(skillPlaceholder.String() + "|!`[^`]+`")
var skillArguments = regexp.MustCompile(`(?:^|\n)ARGUMENTS: [^\n]*\z`)

const skillTruncation = "[... skill content truncated for compaction"

func renderSkill(text, path string) string {
	return expandSkillDir(strip(skillFrontmatter.ReplaceAllString(text, "")), path)
}

func expandSkillDir(text, path string) string {
	return strings.ReplaceAll(text, "${CLAUDE_SKILL_DIR}", filepath.Dir(path))
}

func skillPrefixLength(attached, current string, expansions *regexp.Regexp) int {
	body, _, truncated := strings.Cut(attached, skillTruncation)
	body = strip(body)
	parts := expansions.Split(current, -1)
	first, last := parts[0], parts[len(parts)-1]
	if truncated {
		if strings.HasPrefix(first, body) {
			return len(body)
		}
		if len(parts) == 1 || !strings.HasPrefix(body, first) {
			return -1
		}
		remaining := body[len(first):]
		for i, match := range expansions.FindAllStringIndex(current, -1) {
			literal := parts[i+1]
			if literal == "" {
				continue
			}
			_, tail, found := strings.Cut(remaining, literal)
			if !found {
				for length := min(len(remaining), len(literal)-1); length > 0; length-- {
					if utf8.RuneStart(literal[length]) && strings.HasSuffix(remaining, literal[:length]) {
						return match[1] + length
					}
				}
				return -1
			}
			remaining = tail
			if remaining == "" {
				return match[1] + len(literal)
			}
		}
		return -1
	}

	for _, shown := range []string{body, strings.TrimRightFunc(skillArguments.ReplaceAllString(body, ""), isSpace)} {
		if len(parts) == 1 {
			if shown == current {
				return len(current)
			}
			continue
		}
		if !strings.HasPrefix(shown, first) || !strings.HasSuffix(shown, last) || len(shown) < len(first)+len(last) {
			continue
		}
		remaining := shown[len(first) : len(shown)-len(last)]
		matched := true
		for _, literal := range parts[1 : len(parts)-1] {
			if literal == "" {
				continue
			}
			var found bool
			_, remaining, found = strings.Cut(remaining, literal)
			if !found {
				matched = false
				break
			}
		}
		if matched {
			return len(current)
		}
	}
	return -1
}
