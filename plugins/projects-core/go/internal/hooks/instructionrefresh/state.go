package instructionrefresh

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"unicode/utf8"
)

type object map[string]any

func fields(value any) object {
	result, _ := value.(map[string]any)
	return result
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func array(value any) []any {
	items, _ := value.([]any)
	return items
}

func integer(value any) (int, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	n, err := number.Int64()
	return int(n), err == nil && int64(int(n)) == n
}

func truth(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case json.Number:
		n, _ := value.Float64()
		return n != 0
	case []any:
		return len(value) != 0
	case map[string]any:
		return len(value) != 0
	default:
		return true
	}
}

func decode(data []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(target); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("multiple JSON values")
	}
	return nil
}

// Ledger order determines which file is injected first. Values on disk are
// null (pending), true (reread on compact), false (recall required), or a digest
// string (empty when the context contains a stale copy).
type ledger struct {
	keys   []string
	values map[string]any
}

func (l *ledger) set(key string, value any) {
	if l.values == nil {
		l.values = make(map[string]any)
	}
	if _, exists := l.values[key]; !exists {
		l.keys = append(l.keys, key)
	}
	l.values[key] = value
}

func (l *ledger) remove(key string) {
	for i, old := range l.keys {
		if old == key {
			l.keys = append(l.keys[:i], l.keys[i+1:]...)
			delete(l.values, key)
			return
		}
	}
}

func (l *ledger) MarshalJSON() ([]byte, error) {
	var data bytes.Buffer
	data.WriteByte('{')
	for i, key := range l.keys {
		if i > 0 {
			data.WriteByte(',')
		}
		name, _ := json.Marshal(key)
		value, err := json.Marshal(l.values[key])
		if err != nil {
			return nil, err
		}
		data.Write(name)
		data.WriteByte(':')
		data.Write(value)
	}
	data.WriteByte('}')
	return data.Bytes(), nil
}

func (l *ledger) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	// Check the object boundary before consuming keys.
	start, err := d.Token()
	if err != nil {
		return err
	}
	if start != json.Delim('{') {
		return errors.New("ledger must be a JSON object")
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		var value any
		if err := d.Decode(&value); err != nil {
			return err
		}
		l.set(key.(string), value)
	}
	_, err = d.Token()
	return err
}

type progress struct {
	Key     string `json:"key,omitempty"`
	Path    string `json:"path"`
	Version string `json:"version"`
	Next    int    `json:"next"`
}

type instructionSource struct {
	Path   *string `json:"path"`
	SHA256 string  `json:"sha256"`
}

type compactRecord struct {
	Epoch        string             `json:"epoch"`
	Instructions instructionSource  `json:"instructions"`
	Pending      []string           `json:"pending"`
	Delivered    map[string]*string `json:"delivered"`
}

type pendingSkill struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Retries int    `json:"retries"`
}

type state struct {
	Files               *ledger           `json:"files"`
	Before              *ledger           `json:"before"`
	After               *ledger           `json:"after"`
	SkillBases          []string          `json:"skill_bases"`
	Instructions        *string           `json:"instructions,omitempty"`
	Continuation        *string           `json:"continuation,omitempty"`
	SkillPaths          map[string]string `json:"skill_paths,omitempty"`
	SkillReads          []string          `json:"skill_reads,omitempty"`
	SkillNotice         []string          `json:"skill_notice,omitempty"`
	SkillMD             *ledger           `json:"skill_md,omitempty"`
	LiveSkills          *ledger           `json:"live_skills,omitempty"`
	Sending             *progress         `json:"sending,omitempty"`
	SourceCursor        *progress         `json:"source_cursor,omitempty"`
	MarkdownCursor      *progress         `json:"markdown_cursor,omitempty"`
	SourceRevision      *string           `json:"source_revision,omitempty"`
	SourceBodyDigest    *string           `json:"source_body_digest,omitempty"`
	SkillRendered       map[string]string `json:"skill_rendered,omitempty"`
	EpochReads          []string          `json:"epoch_reads,omitempty"`
	Omitted             []string          `json:"omitted,omitempty"`
	RecoveredReads      bool              `json:"recovered_reads,omitempty"`
	SkillTranscriptRows *int              `json:"skill_transcript_rows,omitempty"`
	PendingSkills       []pendingSkill    `json:"pending_skills,omitempty"`
	Compact             *compactRecord    `json:"compact,omitempty"`
}

func statePath(event object) string {
	id := stringValue(event["session_id"])
	if id == "" || id == "." || filepath.Base(id) != id {
		return ""
	}
	root, set := os.LookupEnv("INSTRUCTION_REFRESH_STATE_DIR")
	if !set {
		root = filepath.Join(tempDirectory(), "instruction-refresh")
	}
	return filepath.Join(root, id+".json")
}

func tempDirectory() string {
	candidates := []string{os.Getenv("TMPDIR"), os.Getenv("TEMP"), os.Getenv("TMP"), "/tmp", "/var/tmp", "/usr/tmp", "."}
	for _, directory := range candidates {
		if directory == "" {
			continue
		}
		directory, err := filepath.Abs(directory)
		if err != nil {
			continue
		}
		probe, err := os.CreateTemp(directory, ".instruction-refresh-")
		if err == nil {
			probe.Close()
			os.Remove(probe.Name())
			return directory
		}
	}
	return os.TempDir()
}

func editState[T any](path string, change func(*state) T) (T, bool) {
	var zero T
	if path == "" || os.MkdirAll(filepath.Dir(path), 0777) != nil {
		return zero, false
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return zero, false
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return zero, false
	}
	snapshot, err := io.ReadAll(file)
	if err != nil {
		return zero, false
	}
	var s state
	var original map[string]json.RawMessage
	if len(snapshot) == 0 {
		s = state{Files: new(ledger), Before: new(ledger), After: new(ledger), SkillBases: []string{}}
	} else if !utf8.Valid(snapshot) || decode(snapshot, &s) != nil || s.Files == nil || s.Before == nil || s.After == nil || s.SkillBases == nil {
		return zero, false
	} else {
		json.Unmarshal(snapshot, &original)
	}
	before, _ := json.Marshal(&s)
	result := change(&s)
	after, err := json.Marshal(&s)
	if err != nil {
		return zero, false
	}
	if original != nil {
		if bytes.Equal(before, after) {
			return result, true
		}
		var oldValue, newValue object
		decode(before, &oldValue)
		decode(after, &newValue)
		if reflect.DeepEqual(oldValue, newValue) {
			return result, true
		}
		// Keep fields this binary did not change, including keys from other versions.
		var previous, current map[string]json.RawMessage
		json.Unmarshal(before, &previous)
		json.Unmarshal(after, &current)
		for key := range previous {
			if _, exists := current[key]; !exists {
				delete(original, key)
			}
		}
		for key, value := range current {
			if !bytes.Equal(previous[key], value) {
				original[key] = value
			}
		}
		after, err = json.Marshal(original)
		if err != nil {
			return zero, false
		}
	}
	if _, err := file.WriteAt(after, 0); err != nil {
		return zero, false
	}
	if err := file.Truncate(int64(len(after))); err != nil {
		return zero, false
	}
	return result, true
}
