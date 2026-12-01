package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"golang.org/x/term"
)

// computeTableWidths calculates column widths across one or multiple tables so vertical borders align cleanly,
// expanding or shrinking the last column to fit targetTotalWidth.
func computeTableWidths(headers []string, allRows [][][]string, targetTotalWidth int) []int {
	colCount := len(headers)
	if colCount == 0 {
		return nil
	}
	widths := make([]int, colCount)
	for i, h := range headers {
		widths[i] = stringDisplayWidth(h)
	}
	for _, rows := range allRows {
		for _, row := range rows {
			for i := 0; i < colCount && i < len(row); i++ {
				cell := sanitizeSingleLine(row[i])
				if w := stringDisplayWidth(cell); w > widths[i] {
					widths[i] = w
				}
			}
		}
	}

	// Cap first column (SKILL name) at 32 chars so an unusually long folder name never starves DESCRIPTION
	if colCount > 1 && widths[0] > 32 {
		widths[0] = 32
	}

	if targetTotalWidth > 0 && colCount >= 1 {
		overhead := 3*colCount + 1
		fixedSum := overhead
		for i := 0; i < colCount-1; i++ {
			fixedSum += widths[i]
		}
		minLast := 26
		desiredLast := targetTotalWidth - fixedSum
		if desiredLast < minLast {
			desiredLast = minLast
		}
		widths[colCount-1] = desiredLast
	}
	return widths
}

// renderBoxTable prints a single Unicode box-drawing table with CJK-aware column alignment.
func renderBoxTable(w io.Writer, headers []string, rows [][]string, maxTotalWidth int) {
	widths := computeTableWidths(headers, [][][]string{rows}, maxTotalWidth)
	renderBoxTableWithWidths(w, headers, rows, widths)
}

// renderBoxTableWithWidths prints a Unicode box-drawing table using precomputed column widths.
func renderBoxTableWithWidths(w io.Writer, headers []string, rows [][]string, widths []int) {
	if len(headers) == 0 || len(widths) == 0 {
		return
	}
	writeHorizontalBorder(w, widths, "┌", "┬", "┐")
	writeDataRow(w, headers, widths)
	writeHorizontalBorder(w, widths, "├", "┼", "┤")
	for _, row := range rows {
		writeDataRow(w, row, widths)
	}
	writeHorizontalBorder(w, widths, "└", "┴", "┘")
}

func writeHorizontalBorder(w io.Writer, widths []int, left, mid, right string) {
	var sb strings.Builder
	sb.WriteString(left)
	for i, cw := range widths {
		sb.WriteString(strings.Repeat("─", cw+2))
		if i < len(widths)-1 {
			sb.WriteString(mid)
		}
	}
	sb.WriteString(right)
	sb.WriteByte('\n')
	_, _ = io.WriteString(w, sb.String())
}

func writeDataRow(w io.Writer, cells []string, widths []int) {
	var sb strings.Builder
	sb.WriteString("│")
	for i, cw := range widths {
		val := ""
		if i < len(cells) {
			val = sanitizeSingleLine(cells[i])
		}
		truncated := truncateDisplayWidth(val, cw)
		padded := padRightDisplayWidth(truncated, cw)
		sb.WriteByte(' ')
		sb.WriteString(padded)
		sb.WriteString(" │")
	}
	sb.WriteByte('\n')
	_, _ = io.WriteString(w, sb.String())
}

func sanitizeSingleLine(s string) string {
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

func padRightDisplayWidth(s string, targetWidth int) string {
	cur := stringDisplayWidth(s)
	if cur >= targetWidth {
		return s
	}
	return s + strings.Repeat(" ", targetWidth-cur)
}

func truncateDisplayWidth(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if stringDisplayWidth(s) <= maxWidth {
		return s
	}
	if maxWidth <= 3 {
		var out strings.Builder
		w := 0
		for _, r := range s {
			rw := runeDisplayWidth(r)
			if w+rw > maxWidth {
				break
			}
			out.WriteRune(r)
			w += rw
		}
		return out.String()
	}

	limit := maxWidth - 3
	var out strings.Builder
	w := 0
	for _, r := range s {
		rw := runeDisplayWidth(r)
		if w+rw > limit {
			break
		}
		out.WriteRune(r)
		w += rw
	}
	out.WriteString("...")
	return out.String()
}

func stringDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeDisplayWidth(r)
	}
	return w
}

// runeDisplayWidth returns terminal cell width (2 for East Asian Wide/Fullwidth characters, 1 for standard printable runes).
func runeDisplayWidth(r rune) int {
	if r == 0 || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hangul, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) {
		return 2
	}
	switch {
	case r >= 0x1100 && r <= 0x115F,
		r >= 0x2E80 && r <= 0x303E,
		r >= 0x3040 && r <= 0x33FF,
		r >= 0xFE10 && r <= 0xFE6F,
		r >= 0xFF01 && r <= 0xFF60,
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1FAFF,
		r >= 0x20000 && r <= 0x3FFFD:
		return 2
	}
	return 1
}

func detectTableMaxWidth() int {
	if fd := int(os.Stdout.Fd()); term.IsTerminal(fd) {
		if w, _, err := term.GetSize(fd); err == nil && w > 80 {
			if w > 136 {
				return 136
			}
			return w
		}
	}
	return 112
}

func shortenHome(p, home string) string {
	if home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	prefix := strings.TrimRight(home, "/") + "/"
	if strings.HasPrefix(p, prefix) {
		return "~/" + p[len(prefix):]
	}
	return fmt.Sprintf("%s", p)
}
