package instructionsize

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

const limit = 16000

var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func Run() int {
	files, _ := filepath.Glob("projects/*.md")
	projects := make(map[string]struct{})
	for _, path := range files {
		name, _, _ := strings.Cut(filepath.Base(path), ".")
		if name != "" {
			projects[name] = struct{}{}
		}
	}

	status := 0
	for _, name := range slices.Sorted(maps.Keys(projects)) {
		size, err := instructionBytes(name)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		mark := "OK"
		if size > limit {
			mark = "上限超え"
			status = 1
		}
		fmt.Printf("%s: %d / %d バイト（残り %d） %s\n", name, size, limit, limit-size, mark)
	}
	return status
}

func instructionBytes(name string) (int, error) {
	common, err := readText("common.md")
	if err != nil {
		return 0, err
	}
	size := len(common) + len("\n")
	source := "common.md"
	path := "projects/" + name + ".md"
	if _, err := os.Stat(path); err == nil {
		project, err := readText(path)
		if err != nil {
			return 0, err
		}
		size += len(project) + len("\n")
		source += " + " + path
	}
	return size + len("原文: u-ichi/claude-projects-config@0000000（"+source+"）"), nil
}

func readText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(data) {
		return "", fmt.Errorf("%s: invalid UTF-8", path)
	}
	return newlines.Replace(string(data)), nil
}
