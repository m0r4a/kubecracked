package challenge

import (
	"fmt"
	"strings"
)

// Markdown renders the challenge as a markdown document, revealing the first
// `hints` hints and optionally the reference solution.
func (c *Challenge) Markdown(hints int, solution bool) string {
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
	b.WriteString("\n\n")
	b.WriteString(c.BodyMarkdown(hints, solution))
	return b.String()
}

// BodyMarkdown is Markdown without the title and id line: the description,
// hints and solution.
func (c *Challenge) BodyMarkdown(hints int, solution bool) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(c.Description))
	b.WriteString("\n")
	if len(c.Hints) > 0 {
		fmt.Fprintf(&b, "\n## Hints (%d/%d)\n\n", min(hints, len(c.Hints)), len(c.Hints))
		for i := 0; i < hints && i < len(c.Hints); i++ {
			fmt.Fprintf(&b, "%d. %s\n", i+1, strings.TrimSpace(c.Hints[i]))
		}
		if hints < len(c.Hints) {
			b.WriteString("\n*Press `h` (or run `kc hint`) to reveal the next hint.*\n")
		}
	}
	if solution {
		b.WriteString("\n## Solution\n\n")
		if n := strings.TrimSpace(c.Solution.Notes); n != "" {
			b.WriteString(n + "\n\n")
		}
		if m := strings.TrimSpace(c.Solution.Manifests); m != "" {
			b.WriteString("```yaml\n" + m + "\n```\n\n")
		}
		if s := strings.TrimSpace(c.Solution.Script); s != "" {
			b.WriteString("```bash\n" + s + "\n```\n")
		}
	}
	return b.String()
}
