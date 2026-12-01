package reflect

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	originMain         = "origin/main"
	watchFile          = "watch.md"
	coordinatorHeading = "## コーディネーターの指示"
	originLabel        = "原文:"
	originPrefix       = originLabel + " u-ichi/claude-projects-config@"
	minuteLayout       = "2006-01-02 15:04"
)

var (
	projectPattern = regexp.MustCompile(`(?m)^原文:.*?projects/([^.\p{Z}\s\x0b\x1c-\x1f\x{85}]+)\.md`)
	replyPattern   = regexp.MustCompile(regexp.QuoteMeta(originPrefix) + `([0-9a-f]{7,40})`)
	timePattern    = regexp.MustCompile(`(\p{Nd}{4}-\p{Nd}{2}-\p{Nd}{2} \p{Nd}{2}:\p{Nd}{2}) UTC`)
	lineBreak      = regexp.MustCompile(`\r\n|[\r\n\v\f\x1c-\x1e\x{85}\x{2028}\x{2029}]`)
	newlines       = strings.NewReplacer("\r\n", "\n", "\r", "\n")
)

type syncRun struct {
	dir, outbox string
	toPrint     bool
}

func Run(args []string) int {
	run := syncRun{
		dir:     env("CONFIG_SYNC_DIR", "/mnt/project-files/config-sync"),
		outbox:  env("HOURLY_OUTBOX", "/mnt/project-files/hourly-run/outbox/config-sync.md"),
		toPrint: slices.Contains(args, "--print"),
	}
	note, err := run.reflect(env("HOURLY_GATE_REPO_ROOT", "/home/claude"))
	if err != nil {
		note = fmt.Sprintf("失敗：prtool reflect が止まった（%s）", failureText(err))
	}
	fmt.Println(note)
	return 0
}

func env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func join(dir, name string) string {
	if dir == "" || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

func readText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return decodeText(data)
}

func (r syncRun) read(name string) (string, error) {
	text, err := readText(join(r.dir, name))
	if _, ok := err.(*os.PathError); ok {
		return "", nil
	}
	return text, err
}

func (r syncRun) write(name, content string) error {
	return os.WriteFile(join(r.dir, name), []byte(content), 0666)
}

func appendText(path, text string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0666)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(text)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func (r syncRun) send(text string) error {
	if r.toPrint {
		_, err := fmt.Fprintln(os.Stderr, text)
		return err
	}
	parent := ""
	if slash := strings.LastIndex(r.outbox, "/"); slash >= 0 {
		parent = strings.TrimRight(r.outbox[:slash+1], "/")
		if parent == "" {
			parent = r.outbox[:slash+1]
		}
	}
	if parent == "" {
		return &os.PathError{Path: parent, Err: syscall.ENOENT}
	}
	if err := os.MkdirAll(parent, 0777); err != nil {
		return err
	}
	return appendText(r.outbox, "宛先：coordinator\n"+text+"\n---\n")
}

func (r syncRun) reflect(root string) (string, error) {
	repo, err := findRepo(root)
	if err != nil {
		return "", err
	}
	if _, err := repo.git("fetch", "-q", "--depth=200", "origin", "main"); err != nil {
		return "", err
	}
	ref, err := repo.git("rev-parse", "--short=7", originMain)
	if err != nil {
		return "", err
	}
	sha := trimSpace(ref)
	current, err := r.read("current.md")
	if err != nil {
		return "", err
	}
	paths := []string{"common.md"}
	project := ""
	if match := projectPattern.FindStringSubmatch(current); match != nil {
		project = match[1]
	} else {
		project, err = r.read("project")
		if err != nil {
			return "", err
		}
		project = trimSpace(project)
	}
	if project != "" {
		paths = append(paths, "projects/"+project+".md")
	}

	applied, err := r.read("applied-sha")
	if err != nil {
		return "", err
	}
	applied = trimSpace(applied)
	watch, err := r.read(watchFile)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()

	body, src, err := repo.body(paths)
	if err != nil {
		return "", err
	}
	next := body + originPrefix + sha + "（" + src + "）"

	head, tail, heading := strings.Cut(watch, coordinatorHeading)
	var done []string
	if heading {
		for _, match := range replyPattern.FindAllStringSubmatch(tail, -1) {
			same, err := repo.sameIfExists(match[1], paths)
			if err != nil {
				return "", err
			}
			if same {
				done = append(done, "@"+match[1])
			}
		}
	}
	if len(done) > 0 {
		kept := filterLines(tail, func(line string) bool {
			return !slices.ContainsFunc(done, func(ref string) bool { return strings.Contains(line, ref) })
		})
		if err := r.write(watchFile, head+coordinatorHeading+kept+"\n"); err != nil {
			return "", err
		}
		if err := r.write("next.md", next); err != nil {
			return "", err
		}
		next, err := readText(join(r.dir, "next.md"))
		if err != nil {
			return "", err
		}
		if err := r.write("current.md", next); err != nil {
			return "", err
		}
		return "反映 " + sha + "（反映済みを記録）", r.write("applied-sha", sha)
	}

	same := false
	if index := strings.LastIndex(current, originLabel); index >= 0 {
		same = current[:index] == body
	}
	if !same && applied != "" {
		same, err = repo.sameIfExists(applied, paths)
		if err != nil {
			return "", err
		}
	}
	if same {
		if applied != sha {
			err = r.write("applied-sha", sha)
		}
		return "反映 変わりなし", err
	}

	if err := r.write("next.md", next); err != nil {
		return "", err
	}
	lines := splitLines(watch, false)
	times, err := asked(lines, sha)
	if err != nil {
		return "", err
	}
	stamp := now.Format(minuteLayout) + " UTC " + sha + " "
	if len(times) > 0 && heading && strings.Contains(tail, "読めな") && !hasNote(lines, sha, "全文で依頼") {
		next, err := readText(join(r.dir, "next.md"))
		if err != nil {
			return "", err
		}
		if err := r.sendFullText(next, sha); err != nil {
			return "", err
		}
		kept := filterLines(tail, func(line string) bool { return !strings.Contains(line, "読めな") })
		return "反映 " + sha + "（全文で依頼した）", r.write(watchFile,
			head+coordinatorHeading+kept+"\n"+stamp+"置き換えを依頼（全文で依頼、prtool reflect）\n")
	}
	if len(times) > 0 {
		if now.Sub(times[len(times)-1]) < 3*time.Hour {
			return "反映 " + sha + "（返事待ち）", nil
		}
		if len(times) >= 2 {
			if applied == "" {
				applied = "なし"
			}
			return "失敗：" + sha + " の置き換えを確認できない（applied-sha は " + applied + "）", nil
		}
	}

	next, err = readText(join(r.dir, "next.md"))
	if err != nil {
		return "", err
	}
	if len(next) > 16000 {
		if hasNote(lines, sha, "上限超え") {
			return "反映 上限超え", nil
		}
		if err := r.send(strings.ReplaceAll(limitNote, "{sha}", sha)); err != nil {
			return "", err
		}
		return "反映 上限超え", appendText(join(r.dir, watchFile), stamp+"上限超えを送った\n")
	}
	log, err := repo.log(applied, paths)
	if err != nil {
		return "", err
	}
	if log == "" {
		log = sha
	}
	if err := r.send(request(sha, log)); err != nil {
		return "", err
	}
	note := "置き換えを依頼（反映、prtool reflect）"
	if len(times) > 0 {
		note += "。送り直し"
	}
	return "反映 " + sha + "（依頼した）", appendText(join(r.dir, watchFile), stamp+note+"\n")
}

func request(sha, log string) string {
	return strings.NewReplacer("{sha}", sha, "{log}", log).Replace(requestText)
}

func (r syncRun) sendFullText(text, sha string) error {
	var parts []string
	var part strings.Builder
	count := 0
	for _, line := range splitLines(text, true) {
		length := utf8.RuneCountInString(line)
		if count > 0 && count+length > 1800 {
			parts = append(parts, part.String())
			part.Reset()
			count = 0
		}
		part.WriteString(line)
		count += length
	}
	parts = append(parts, part.String())
	for i, part := range parts {
		if err := r.send(fmt.Sprintf("全文 %d/%d（main %s）\n%s", i+1, len(parts), sha, strings.TrimSuffix(part, "\n"))); err != nil {
			return err
		}
	}
	message := request(sha, sha)
	first := strings.ReplaceAll(splitFirst, "{n}", strconv.Itoa(len(parts)))
	return r.send(message[:strings.Index(message, "(1)")] + first + message[strings.Index(message, "(2)"):])
}

func asked(lines []string, sha string) ([]time.Time, error) {
	var times []time.Time
	for _, line := range lines {
		if !strings.Contains(line, sha) || !strings.Contains(line, "依頼") {
			continue
		}
		if match := timePattern.FindStringSubmatch(line); match != nil {
			at, err := time.Parse(minuteLayout, match[1])
			if err != nil || at.Year() == 0 {
				return nil, pythonISOError(match[1], err)
			}
			times = append(times, at)
		}
	}
	return times, nil
}

func hasNote(lines []string, sha, note string) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		return strings.Contains(line, sha) && strings.Contains(line, note)
	})
}

func filterLines(text string, keep func(string) bool) string {
	lines := splitLines(text, false)
	return strings.Join(slices.DeleteFunc(lines, func(line string) bool { return !keep(line) }), "\n")
}

func splitLines(text string, keepEnds bool) []string {
	var lines []string
	start := 0
	for _, bounds := range lineBreak.FindAllStringIndex(text, -1) {
		end := bounds[0]
		if keepEnds {
			end = bounds[1]
		}
		lines = append(lines, text[start:end])
		start = bounds[1]
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

func trimSpace(text string) string {
	return strings.TrimFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r >= '\x1c' && r <= '\x1f' })
}
