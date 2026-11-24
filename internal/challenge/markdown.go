package challenge

import (
	"fmt"
	"strings"
)

// Reveal says how much of a challenge to show besides its description.
type Reveal struct {
	Hints    int  // number of hints revealed
	Solution bool // show the reference solution
}

// Markdown renders the challenge as a markdown document.
func (c *Challenge) Markdown(r Reveal) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", c.Title)
	ns := c.NS()
	if ns == "" {
		ns = "none"
	}
	fmt.Fprintf(&b, "`%s` · **%s** · namespace `%s`", c.ID, c.Type, ns)
	if len(c.Requires) > 0 {
		fmt.Fprintf(&b, " · requires *%s*", strings.Join(c.Requires, ", "))
	}
	if len(c.Tags) > 0 {
		fmt.Fprintf(&b, " · %s", strings.ToUpper(strings.Join(c.Tags, " ")))
	}
	b.WriteString("\n\n")
	b.WriteString(c.BodyMarkdown(r))
	return b.String()
}

// BodyMarkdown is Markdown without the title and id line: the description,
// hints and solution.
func (c *Challenge) BodyMarkdown(r Reveal) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(c.Description))
	b.WriteString("\n")
	if len(c.Hints) > 0 {
		fmt.Fprintf(&b, "\n## Hints (%d/%d)\n\n", min(r.Hints, len(c.Hints)), len(c.Hints))
		for i := 0; i < r.Hints && i < len(c.Hints); i++ {
			fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(c.Hints[i]))
		}
		if r.Hints < len(c.Hints) {
			b.WriteString("\n*Press `h` (or run `kc hint`) to reveal the next hint.*\n")
		}
	}
	if r.Solution {
		b.WriteString("\n" + c.SolutionMarkdown())
	}
	return b.String()
}

// SolutionMarkdown is the reference solution: notes, manifests and script.
func (c *Challenge) SolutionMarkdown() string {
	var b strings.Builder
	b.WriteString("## Solution\n\n")
	if n := strings.TrimSpace(c.Solution.Notes); n != "" {
		b.WriteString(n + "\n\n")
	}
	if m := strings.TrimSpace(c.Solution.Manifests); m != "" {
		b.WriteString("```yaml\n" + m + "\n```\n\n")
	}
	if s := strings.TrimSpace(c.Solution.Script); s != "" {
		b.WriteString("```bash\n" + s + "\n```\n")
	}
	return b.String()
}

// DocsMarkdown lists the docs with their URLs, for the CLI. When visible is
// false it only says that they are hidden (see DocsVisible).
func (c *Challenge) DocsMarkdown(visible bool) string {
	if len(c.Docs) == 0 {
		return ""
	}
	if !visible {
		return "## Docs\n\n*The docs unlock with the first hint, since they can give the cause away.*\n"
	}
	var b strings.Builder
	b.WriteString("## Docs\n\n")
	for _, d := range c.Docs {
		fmt.Fprintf(&b, "- **%s** · %s\n  %s\n", d.Title, d.Summary, d.URL)
		if d.Explain != "" {
			fmt.Fprintf(&b, "  `kubectl explain %s`\n", d.Explain)
		}
	}
	return b.String()
}
