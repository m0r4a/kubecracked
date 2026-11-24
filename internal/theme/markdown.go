package theme

import (
	"regexp"
	"strings"

	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
)

func sp(s string) *string { return &s }

// markdownStyle is dracula with the accents pulled toward violet/indigo.
func markdownStyle() ansi.StyleConfig {
	s := styles.DraculaStyleConfig
	s.Document.Margin = new(uint)
	s.Document.Color = sp("#E9E4FF")
	s.Heading.Color = sp("#A78BFA")
	s.H1.Color = sp("#F5F3FF")
	s.H1.BackgroundColor = sp("#6D28D9")
	s.H1.Prefix, s.H1.Suffix = " ", " "
	s.H2.Color = sp("#C4B5FD")
	s.Strong.Color = sp("#C4B5FD")
	s.Emph.Color = sp("#A5B4FC")
	s.Code.Color = sp("#D8B4FE")
	s.Code.BackgroundColor = sp("#2A2146")
	s.CodeBlock.Color = sp("#D8B4FE")
	s.CodeBlock.Margin = new(uint)
	s.Link.Color = sp("#818CF8")
	s.LinkText.Color = sp("#A78BFA")
	s.Enumeration.Color = sp("#818CF8")
	s.Item.Color = sp("#A78BFA")
	s.BlockQuote.Color = sp("#A5B4FC")
	s.HorizontalRule.Color = sp("#4B4870")
	// Task lists ("- [ ] ..."), used for a task's subtasks.
	s.Task.Ticked = IconChecked + " "
	s.Task.Unticked = IconUnchecked + " "
	return s
}

// Markdown renders md for a terminal of the given width.
func Markdown(md string, width int) string {
	r, err := glamour.NewTermRenderer(glamour.WithStyles(markdownStyle()), glamour.WithWordWrap(max(width, 20)))
	if err != nil {
		return md
	}
	out, err := r.Render(joinListLines(md))
	if err != nil {
		return md
	}
	return strings.Trim(out, "\n")
}

// listItem matches the start of a list item: "- ", "* " or "1. ".
var listItem = regexp.MustCompile(`^\s*([-*]|\d+\.) `)

// joinListLines joins the lines that continue a list item to it. Glamour
// keeps those soft line breaks inside list items as real ones, so an item
// wrapped in the YAML would break in the middle of a line on screen.
func joinListLines(md string) string {
	var out []string
	inItem, inFence := false, false
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			inItem = false
		}
		switch {
		case inFence || trimmed == "":
			inItem = false
		case listItem.MatchString(line):
			inItem = true
		case inItem && line != trimmed: // indented: it continues the item above
			out[len(out)-1] += " " + trimmed
			continue
		default:
			inItem = false
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
