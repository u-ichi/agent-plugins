package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIUpdateSettingsCompatibleWithProjectsCore2Reflect(t *testing.T) {
	tmp := t.TempDir()
	storeRoot := filepath.Join(tmp, "store")
	t.Setenv("ORCA_PROJECTS_DIR", storeRoot)

	cfgRepo := filepath.Join(tmp, "projects-core-config")
	skillFile := filepath.Join(cfgRepo, "plugins", "thread-conduct", "skills", "thread-rules", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillFile, []byte("---\nname: thread-rules\ndescription: rules\n---\n# Thread Rules\n"), 0644); err != nil {
		t.Fatal(err)
	}
	nextMD := filepath.Join(tmp, "next.md")
	const inst = "# Dashboard Instructions\n原文: u-ichi/projects-core-config@abc1234（AGENTS.md、projects/dashboard/AGENTS.md）\n"
	if err := os.WriteFile(nextMD, []byte(inst), 0600); err != nil {
		t.Fatal(err)
	}

	// Exact invocation signature executed by plugins/projects-core2/go/cmd/projects-core2/reflect.go:
	// orca-projects project update-settings --project <name> --instructions-file <next.md> --config-repo-dir <dir> --sha <sha>
	var out bytes.Buffer
	code, err := run(context.Background(), []string{
		"project", "update-settings",
		"--project", "dashboard",
		"--instructions-file", nextMD,
		"--config-repo-dir", cfgRepo,
		"--sha", "abc1234",
	}, strings.NewReader(""), &out)
	if err != nil || code != 0 {
		t.Fatalf("CLI exit=%d err=%v out=%s", code, err, out.String())
	}

	var getOut bytes.Buffer
	code, err = run(context.Background(), []string{"project", "get", "--project", "dashboard", "--json"}, strings.NewReader(""), &getOut)
	if err != nil || code != 0 {
		t.Fatalf("project get exit=%d err=%v", code, err)
	}
	if !strings.Contains(getOut.String(), `"applied_sha": "abc1234"`) {
		t.Fatalf("missing applied_sha in project get output:\n%s", getOut.String())
	}
	savedInst, err := os.ReadFile(filepath.Join(storeRoot, "projects", "dashboard", "instructions", "current.md"))
	if err != nil || string(savedInst) != inst {
		t.Fatalf("saved instructions mismatch: %q err=%v", string(savedInst), err)
	}
	if _, err := os.Stat(filepath.Join(storeRoot, "projects", "dashboard", "skills", "thread-rules", "SKILL.md")); err != nil {
		t.Fatalf("expected synced thread-rules skill: %v", err)
	}
}
