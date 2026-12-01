package automodeallow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const section = "## auto mode の classifier で許可するコマンド"
const outputPath = "plugins/project-rules/hooks/auto_mode_allow.json"
const usage = `common.settings.md と projects/*.settings.md の「auto mode の classifier で許可するコマンド」の表から、plugin の autoMode.allow を作る。

リポジトリのルートで実行する。
    plugins/project-rules/tools/prtool build-auto-mode-allow          auto_mode_allow.json を作り直す
    plugins/project-rules/tools/prtool build-auto-mode-allow --check  auto_mode_allow.json が表と一致するかを確認する
`

func Run(args []string) int {
	check := len(args) == 1 && args[0] == "--check"
	if len(args) != 0 && !check {
		fmt.Fprint(os.Stderr, usage+"\n")
		return 2
	}
	if err := build(check); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

func build(check bool) error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	common := filepath.Join(root, "common.settings.md")
	output := filepath.Join(root, outputPath)
	allow := []string{"$defaults"}
	if _, err := os.Stat(common); err == nil {
		rows, err := parseTable(common)
		if err != nil {
			return err
		}
		for _, row := range rows {
			allow = append(allow, fmt.Sprintf("Pre-authorized by the user u-ichi for every project (%s, reviewed in u-ichi/claude-projects-config common.settings.md): %s", row.rule, row.sentence))
		}
	}
	projects := filepath.Join(root, "projects")
	entries, _ := os.ReadDir(projects)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".settings.md") {
			continue
		}
		project := strings.TrimSuffix(name, ".settings.md")
		rows, err := parseTable(filepath.Join(projects, name))
		if err != nil {
			return err
		}
		for _, row := range rows {
			allow = append(allow, fmt.Sprintf("Pre-authorized by the user u-ichi for project %s (%s, reviewed in u-ichi/claude-projects-config projects/%s): %s", project, row.rule, name, row.sentence))
		}
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	// A map of strings to string slices can always be encoded to a bytes.Buffer.
	encoder.Encode(map[string][]string{"allow": allow})
	expected := []byte(strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029").Replace(encoded.String()))
	if check {
		actual, err := os.ReadFile(output)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err != nil || !bytes.Equal(actual, expected) {
			return fmt.Errorf("%s が common.settings.md と各 projects/*.settings.md の「auto mode の classifier で許可するコマンド」の表と違う。リポジトリのルートで `plugins/project-rules/tools/prtool build-auto-mode-allow` を実行して作り直し、コミットする", outputPath)
		}
		return nil
	}
	return os.WriteFile(output, expected, 0666)
}

type tableRow struct {
	rule     string
	sentence string
}

func parseTable(path string) ([]tableRow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%s: invalid UTF-8", path)
	}
	const columns = 3
	splitLines := strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n",
		"\x1c", "\n", "\x1d", "\n", "\x1e", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")
	var rows []tableRow
	var inSection, seenHeader, seenSeparator bool
	for i, line := range strings.Split(splitLines.Replace(string(data)), "\n") {
		if strings.HasPrefix(line, "## ") {
			inSection = trimSpace(line) == section
			continue
		}
		if !inSection || !strings.HasPrefix(line, "|") {
			continue
		}
		if strings.Contains(line, `\|`) {
			return nil, fmt.Errorf("%s:%d: 表の行に \\| がある。セルの中に | を書かず、言い換える", path, i+1)
		}
		cells := strings.Split(strings.Trim(trimSpace(line), "|"), "|")
		if len(cells) != columns {
			return nil, fmt.Errorf("%s:%d: 表の行は %d 列のはずが %d 列。セルの中の | が原因のことが多い", path, i+1, columns, len(cells))
		}
		for j := range cells {
			cells[j] = trimSpace(cells[j])
			if cells[j] == "" {
				return nil, fmt.Errorf("%s:%d: 表の行に空のセルがある", path, i+1)
			}
		}
		switch {
		case !seenHeader:
			seenHeader = true
		case !seenSeparator:
			for _, cell := range cells {
				if strings.Trim(cell, "-: ") != "" {
					return nil, fmt.Errorf("%s:%d: 表の見出しの次の行が区切り行(---)でない", path, i+1)
				}
			}
			seenSeparator = true
		default:
			rows = append(rows, tableRow{rule: cells[1], sentence: cells[2]})
		}
	}
	if seenHeader && !seenSeparator {
		return nil, fmt.Errorf("%s: 表に区切り行(---)が無い", path)
	}
	return rows, nil
}

func trimSpace(text string) string {
	return strings.TrimFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f
	})
}
