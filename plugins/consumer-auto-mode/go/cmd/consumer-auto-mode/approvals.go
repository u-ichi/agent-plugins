package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

type approval struct {
	Tool    string    `json:"tool_name"`
	Hash    string    `json:"hash"`
	Created time.Time `json:"created_at"`
	Expires time.Time `json:"expires_at"`
	Rule    string    `json:"rule"`
}

func (r request) hash() string {
	var input map[string]any
	decoder := json.NewDecoder(bytes.NewReader(r.Input))
	decoder.UseNumber()
	if decoder.Decode(&input) != nil {
		return ""
	}
	if r.Tool == "Bash" {
		command, _ := input["command"].(string)
		if command == "" {
			return ""
		}
		delete(input, "description")
	}
	data, err := json.Marshal(map[string]any{"cwd": r.Cwd, "tool_input": input})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// The JSONL file is replaced on consumption, so lock a stable inode instead.
func lockSession(path string) (*os.File, error) {
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func approve(path, tool, hash, rule string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return updateRecords(path, func(rows []approval) []approval {
		now := time.Now()
		return append(rows, approval{Tool: tool, Hash: hash, Rule: rule, Created: now, Expires: now.Add(10 * time.Minute)})
	})
}

func consume(path, tool, hash string) (*approval, error) {
	var match *approval
	err := updateRecords(path, func(rows []approval) []approval {
		for i, a := range rows {
			if a.Tool == tool && a.Hash == hash {
				match = &a
				return slices.Delete(rows, i, i+1)
			}
		}
		return rows
	})
	return match, err
}

func latestApproval(path string) (*approval, error) {
	var latest *approval
	err := updateRecords(path, func(rows []approval) []approval {
		if len(rows) > 0 {
			latest = &rows[len(rows)-1]
		}
		return rows
	})
	return latest, err
}

func (a approval) valid(now time.Time) bool {
	return now.Before(a.Expires) && a.Tool != "" && a.Hash != ""
}

func updateRecords[T interface{ valid(time.Time) bool }](path string, update func([]T) []T) error {
	lock, err := lockSession(path)
	if err != nil {
		return err
	}
	defer lock.Close()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	now := time.Now()
	var rows []T
	for line := range bytes.Lines(data) {
		var row T
		if json.Unmarshal(line, &row) != nil {
			continue
		}
		if row.valid(now) {
			rows = append(rows, row)
		} else if p, ok := any(row).(pendingDenial); ok {
			p.removePayload(path)
		}
	}
	rows = update(rows)
	if len(rows) == 0 {
		if data == nil {
			return nil
		}
		return os.Remove(path)
	}
	var keep bytes.Buffer
	enc := json.NewEncoder(&keep)
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			return err
		}
	}
	if bytes.Equal(data, keep.Bytes()) {
		return nil
	}
	return writeAtomic(path, keep.Bytes())
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".session-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
