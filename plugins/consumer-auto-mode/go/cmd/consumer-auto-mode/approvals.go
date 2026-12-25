package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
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

var traceExport = regexp.MustCompile(`^export TRACEPARENT=00-[0-9a-fA-F]{32}-[0-9a-fA-F]{16}-0[01] TRACESTATE=[a-zA-Z0-9_.:,=@/+-]+; `)

func (r request) hash() string {
	var input map[string]any
	decoder := json.NewDecoder(bytes.NewReader(r.Input))
	decoder.UseNumber()
	if decoder.Decode(&input) != nil {
		return ""
	}
	if r.Tool == "Bash" {
		command, _ := input["command"].(string)
		command = traceExport.ReplaceAllString(command, "")
		if command == "" {
			return ""
		}
		input["command"] = command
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

func approve(path, tool, hash, rule string) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock, err := lockSession(path)
	if err != nil {
		return err
	}
	defer lock.Close()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	// Separate an interrupted append from the next record.
	if info.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			if _, err := f.WriteString("\n"); err != nil {
				return err
			}
		}
	}
	now := time.Now()
	a := approval{Tool: tool, Hash: hash, Created: now, Expires: now.Add(10 * time.Minute), Rule: rule}
	return json.NewEncoder(f).Encode(a)
}

func consume(path, tool, hash string) (*approval, error) {
	lock, err := lockSession(path)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var match *approval
	var keep bytes.Buffer
	now := time.Now()
	discarded := false
	for line := range bytes.Lines(data) {
		var a approval
		if json.Unmarshal(line, &a) != nil || !now.Before(a.Expires) {
			discarded = true
			continue
		}
		if match == nil && a.Tool == tool && a.Hash == hash {
			match = &a
			continue
		}
		keep.Write(line)
	}
	if match == nil && !discarded {
		return nil, nil
	}
	if keep.Len() == 0 {
		return match, os.Remove(path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".approvals-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err = keep.WriteTo(tmp); err != nil {
		tmp.Close()
		return nil, err
	}
	if err = tmp.Close(); err != nil {
		return nil, err
	}
	return match, os.Rename(tmp.Name(), path)
}
