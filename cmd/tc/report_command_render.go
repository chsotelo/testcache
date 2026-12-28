package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"unicode"
)

const (
	lineSeparator      rune = 0x2028
	paragraphSeparator rune = 0x2029
)

// printable replaces control and formatting characters: the log holds text from test runs,
// which must not drive the terminal or break a line of the report.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == lineSeparator || r == paragraphSeparator {
			return ' '
		}
		return r
	}, s)
}

// markdownEscaper keeps log text from being read as markup, a link or a mention.
var markdownEscaper = strings.NewReplacer(
	`\`, `\\`, "|", `\|`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
	"&", "&amp;", "<", "&lt;", ">", "&gt;", "@", "&#64;",
)

func markdownText(s string) string {
	return markdownEscaper.Replace(printable(s))
}

func writeTextReport(w io.Writer, sections []reportSection) error {
	var b strings.Builder
	for i, s := range sections {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s.title + "\n")
		for _, line := range s.lines {
			fmt.Fprintf(&b, "  %s\n", printable(line))
		}
		writeTextTable(&b, s.table)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func writeTextTable(b *strings.Builder, table [][]string) {
	tw := tabwriter.NewWriter(b, 0, 4, 2, ' ', 0)
	for _, row := range table {
		cells := make([]string, len(row))
		for i, c := range row {
			cells[i] = printable(c)
		}
		fmt.Fprintf(tw, "  %s\n", strings.Join(cells, "\t"))
	}
	// A strings.Builder never fails a write.
	_ = tw.Flush()
}

func writeMarkdownReport(w io.Writer, sections []reportSection) error {
	var b strings.Builder
	for i, s := range sections {
		level := "###"
		if i == 0 {
			level = "##"
		}
		fmt.Fprintf(&b, "%s %s\n\n", level, s.title)
		for _, line := range s.lines {
			fmt.Fprintf(&b, "- %s\n", markdownText(line))
		}
		if len(s.lines) > 0 {
			b.WriteString("\n")
		}
		writeMarkdownTable(&b, s.table)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func writeMarkdownTable(b *strings.Builder, table [][]string) {
	for i, row := range table {
		b.WriteString("|")
		for _, c := range row {
			fmt.Fprintf(b, " %s |", markdownText(c))
		}
		b.WriteString("\n")
		if i == 0 {
			b.WriteString("|" + strings.Repeat(" --- |", len(row)) + "\n")
		}
	}
	if len(table) > 0 {
		b.WriteString("\n")
	}
}
