package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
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
	var data []byte
	if r.Tool == "Bash" {
		command, _ := input["command"].(string)
		if command == "" {
			return ""
		}
		data = []byte(command)
	} else {
		data, _ = json.Marshal(input)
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
	lock, err := lockSession(path)
	if err != nil {
		return err
	}
	defer lock.Close()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	now := time.Now()
	a := approval{Tool: tool, Hash: hash, Created: now, Expires: now.Add(10 * time.Minute), Rule: rule}
	if err = json.NewEncoder(f).Encode(a); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func consume(path, tool, hash string) (*approval, error) {
	lock, err := lockSession(path)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	var match *approval
	var keep bytes.Buffer
	enc := json.NewEncoder(&keep)
	now := time.Now()
	expired := false
	for {
		var a approval
		err := dec.Decode(&a)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if !now.Before(a.Expires) {
			expired = true
			continue
		}
		if match == nil && a.Tool == tool && a.Hash == hash {
			match = &a
			continue
		}
		if err := enc.Encode(a); err != nil {
			return nil, err
		}
	}
	if match == nil && !expired {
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
