package instructionrefresh

import (
	"strings"
	"testing"
)

func TestChangedLines(t *testing.T) {
	rest := strings.Repeat("変わらない行\n", 40)
	for _, test := range []struct{ name, before, after, want string }{
		{"same text", "# 手順\n- 一\n" + rest, "# 手順\n- 一\n" + rest, ""},
		{"only blank lines", "# 手順\n\n\n- 一\n" + rest, "# 手順\n- 一\n\n" + rest, ""},
		{"replaced", "# 手順\n- 一\n- 二\n" + rest, "# 手順\n- 一\n- 二を先に\n" + rest,
			"@@ # 手順\n-- 二\n+- 二を先に\n"},
		{"added after a line", "# 手順\n- 一\n- 三\n" + rest, "# 手順\n- 一\n\n- 二\n- 三\n" + rest,
			"@@ # 手順\n - 一\n+- 二\n"},
		{"added first below a heading", "# 手順\n- 二\n" + rest, "# 手順\n- 一\n- 二\n" + rest,
			"@@ # 手順\n+- 一\n"},
		{"removed", "# 手順\n- 一\n- 二\n" + rest, "# 手順\n- 二\n" + rest, "@@ # 手順\n-- 一\n"},
		{"two sections", "前置き\n# 準備\n- 一\n" + rest + "# 後片付け\n- 二\n", "前置き。\n# 準備\n- 一\n" + rest + "# 後片付け\n- 三\n",
			"-前置き\n+前置き。\n@@ # 後片付け\n-- 二\n+- 三\n"},
		{"comment in a code block is no heading", "# 手順\n```sh\n# 注\nls\n```\n" + rest, "# 手順\n```sh\n# 注\nls -l\n```\n" + rest,
			"@@ # 手順\n-ls\n+ls -l\n"},
	} {
		if got, ok := changedLines(test.before, test.after); !ok || got != test.want {
			t.Errorf("%s: %v\ngot:\n%s\nwant:\n%s", test.name, ok, got, test.want)
		}
	}
	if _, ok := changedLines("一\n二\n三\n", "四\n五\n三\n"); ok {
		t.Error("changed lines that are longer than half of the text were accepted")
	}
}

func TestPlatformLine(t *testing.T) {
	const instructions = "## 考え方\n\n- 一\n  - 二\n原文: example-org/settings@abcdef1"
	for _, test := range []struct{ text, line string }{
		{instructions, ""},
		{"The project's instructions:\n    " + strings.ReplaceAll(instructions, "\n", "\n    "), "The project's instructions:"},
		{"The project's instructions:\n    " + strings.ReplaceAll(instructions, "\n", "\n    ") + "\n\n    ", "The project's instructions:"},
	} {
		if line, got := platformLine(test.text); line != test.line || got != instructions {
			t.Errorf("platformLine(%q) = %q, %q", test.text, line, got)
		}
	}
}
