package instructionrefresh

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const changesDetail = "前の内容から - の行を消し、+ の行を足したものに従ってください。ほかの行は変わっていません" +
	"（@@ は見出し、空白で始まる行は + の行の直前にある行です）。"

// keep returns the version of a text that the conversation now holds. In a
// project it also stores the text, because the folder of an old generation is
// deleted and a later update is given as its changed lines.
func (env environment) keep(text string) string {
	version := digest(text)
	if path := env.keptPath(version); env.projects && path != "" && !isFile(path) &&
		os.MkdirAll(filepath.Dir(path), 0700) == nil {
		os.WriteFile(path, []byte(text), 0600)
	}
	return version
}

func (env environment) kept(version string) (string, bool) {
	text, ok := readText(env.keptPath(version))
	return text, ok && digest(text) == version
}

func (env environment) keptPath(version string) string {
	state := env.stateFile()
	if state == "" || version == "" || filepath.Base(version) != version {
		return ""
	}
	return filepath.Join(filepath.Dir(state), "texts", version+".md")
}

var fence = regexp.MustCompile("^[ \t]*(?:```|~~~)")
var headingLine = regexp.MustCompile(`^#{1,6} `)

const contextUnits = 80

// changedLines gives the lines that turn before into after, under the heading
// they belong to. It is empty when only blank lines differ, and not ok when it
// would not be much shorter than after.
func changedLines(before, after string) (string, bool) {
	oldLines, newLines := textLines(before), textLines(after)
	start := 0
	for start < min(len(oldLines), len(newLines)) && oldLines[start] == newLines[start] {
		start++
	}
	oldEnd, newEnd := len(oldLines), len(newLines)
	for oldEnd > start && newEnd > start && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}
	x, y := oldLines[start:oldEnd], newLines[start:newEnd]
	const mostComparisons = 4_000_000
	if len(x)*len(y) > mostComparisons {
		return "", false
	}

	// common[i][j] is the number of lines that x[i:] and y[j:] have in common, in order.
	common := make([][]int, len(x)+1)
	common[len(x)] = make([]int, len(y)+1)
	for i := len(x) - 1; i >= 0; i-- {
		common[i] = make([]int, len(y)+1)
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}

	headings := headingAbove(newLines)
	var out strings.Builder
	shownHeading := -1
	for i, j := 0, 0; i < len(x) || j < len(y); {
		if i < len(x) && j < len(y) && x[i] == y[j] {
			i++
			j++
			continue
		}
		place := start + j
		var removed, added []string
		for i < len(x) || j < len(y) {
			if i < len(x) && j < len(y) && x[i] == y[j] {
				break
			}
			if j == len(y) || i < len(x) && common[i+1][j] >= common[i][j+1] {
				removed = append(removed, x[i])
				i++
			} else {
				added = append(added, y[j])
				j++
			}
		}
		removed, added = withoutBlanks(removed), withoutBlanks(added)
		if len(removed)+len(added) == 0 {
			continue
		}
		heading := headings[place]
		if heading >= 0 && heading != shownHeading {
			out.WriteString("@@ " + newLines[heading] + "\n")
			shownHeading = heading
		}
		if len(removed) == 0 {
			previous := place - 1
			for previous >= 0 && newLines[previous] == "" {
				previous--
			}
			if previous >= 0 && previous != heading {
				line := newLines[previous]
				if cut := cutUnits(line, contextUnits); cut < len(line) {
					line = line[:cut] + "…"
				}
				out.WriteString(" " + line + "\n")
			}
		}
		for _, line := range removed {
			out.WriteString("-" + line + "\n")
		}
		for _, line := range added {
			out.WriteString("+" + line + "\n")
		}
	}
	return out.String(), units(out.String())*2 <= units(after)
}

func textLines(text string) []string {
	all := lines(strip(text))
	for i, line := range all {
		all[i] = strings.TrimRightFunc(line, isSpace)
	}
	return all
}

func withoutBlanks(all []string) []string {
	var kept []string
	for _, line := range all {
		if line != "" {
			kept = append(kept, line)
		}
	}
	return kept
}

// headingAbove gives, for a position between lines, the index of the last
// heading before it, or -1.
func headingAbove(all []string) []int {
	above := make([]int, len(all)+1)
	above[0] = -1
	fenced := false
	for i, line := range all {
		above[i+1] = above[i]
		if fence.MatchString(line) {
			fenced = !fenced
		} else if !fenced && headingLine.MatchString(line) {
			above[i+1] = i
		}
	}
	return above
}
