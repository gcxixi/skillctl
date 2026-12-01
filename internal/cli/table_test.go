package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderBoxTableAlignsMixedCJKAndASCII(t *testing.T) {
	var buf bytes.Buffer
	headers := []string{"SKILL", "STATUS", "HASH", "DESCRIPTION / DETAILS"}
	rows := [][]string{
		{"bark-notify", "valid", "5dddd3e9f7d0", "通过自建 Bark 服务发送即时推送消息，支持分组、URL、图标"},
		{"rex", "symlink", "2123a8fa58bc", "(-> ~/.agents/skills/rex) Use the rex CLI to manage Rex sessions and tabs"},
		{"material-3-skill", "INVALID", "-", "missing root SKILL.md, but found 1 sub-skill(s) underneath"},
	}

	renderBoxTable(&buf, headers, rows, 96)
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 4+len(rows) {
		t.Fatalf("expected %d table lines, got %d:\n%s", 4+len(rows), len(lines), buf.String())
	}

	expectedWidth := stringDisplayWidth(lines[0])
	for i, line := range lines {
		gotWidth := stringDisplayWidth(line)
		if gotWidth != expectedWidth {
			t.Fatalf("line %d display width mismatch: expected %d, got %d\nline: %s\nfull table:\n%s",
				i, expectedWidth, gotWidth, line, buf.String())
		}
	}
}
