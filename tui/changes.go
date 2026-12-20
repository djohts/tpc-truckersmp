package tui

import (
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/djohts/tpc-truckersmp/updater"
)

var inlineCode = regexp.MustCompile("`([^`]+)`")

// renderChanges lists the notes of every release in one scrollable text.
func renderChanges(releases []updater.Release, width int) string {
	blocks := make([]string, len(releases))
	for i, release := range releases {
		blocks[i] = titleStyle.Render(release.Tag) + "\n" + renderNotes(release.Notes, width)
	}
	return strings.Join(blocks, "\n\n")
}

// renderNotes formats the Markdown that release notes use: lists, headings and inline code.
func renderNotes(notes string, width int) string {
	notes = strings.TrimSpace(strings.ReplaceAll(notes, "\r\n", "\n"))
	if notes == "" {
		return mutedStyle.Render("  No release notes")
	}

	var out []string
	for line := range strings.SplitSeq(notes, "\n") {
		text := strings.TrimLeft(line, " \t")
		if text == "" {
			out = append(out, "")
			continue
		}

		prefix := strings.Repeat(" ", 2+len(line)-len(text))
		style := lipgloss.NewStyle()
		if strings.HasPrefix(text, "- ") || strings.HasPrefix(text, "* ") {
			prefix += "• "
			text = text[2:]
		} else if strings.HasPrefix(text, "#") {
			style = style.Bold(true)
			text = strings.TrimLeft(text, "# ")
		}
		text = inlineCode.ReplaceAllStringFunc(text, func(code string) string {
			return codeStyle.Render(strings.Trim(code, "`"))
		})

		body := style.Width(max(width-lipgloss.Width(prefix), 10)).Render(text)
		out = append(out, lipgloss.JoinHorizontal(lipgloss.Top, prefix, body))
	}
	return strings.Join(out, "\n")
}
