package automodeallow_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGeneratedAllowStartsWithDefaultsAndCoversAllTableRows(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "prtool")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/prtool")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build prtool: %v\n%s", err, output)
	}

	const header = "# Example\n\n## auto mode の classifier で許可するコマンド\n\n" +
		"| Command | Reason | Sentence |\n| --- | --- | --- |\n"
	root := t.TempDir()
	fixtures := map[string]string{
		"common.settings.md": header + "| example list | example reason | List example entries. |\n",
		"projects/sample.settings.md": header +
			"| example show | sample reason | Show an example entry. |\n" +
			"| example count | sample reason | Count example entries. |\n",
	}
	for name, content := range fixtures {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "plugins/project-rules/hooks/auto_mode_allow.json")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"build-auto-mode-allow"}, {"build-auto-mode-allow", "--check"}} {
		cmd := exec.CommandContext(t.Context(), binary, args...)
		cmd.Dir = root
		output, err := cmd.CombinedOutput()
		if err != nil || len(output) != 0 {
			t.Fatalf("%v: want exit 0 and no output, got %v and %q", args, err, output)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var generated struct {
		Allow []string `json:"allow"`
	}
	if err := json.Unmarshal(data, &generated); err != nil {
		t.Fatal(err)
	}
	if len(generated.Allow) == 0 || generated.Allow[0] != "$defaults" {
		t.Fatalf("allow = %q, want first entry $defaults", generated.Allow)
	}
	if got := len(generated.Allow) - 1; got != 3 {
		t.Errorf("allow entries after $defaults = %d, want one per fixture row (3)", got)
	}
}
