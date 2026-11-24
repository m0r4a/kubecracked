package challenge

import (
	"fmt"
	"strings"

	"github.com/m0r4a/kubecracked/internal/theme"
)

// Reveal says how much of a challenge to show besides its description.
type Reveal struct {
	Hints    int  // number of hints revealed
	Solution bool // show the reference solution
	// Task is the current task (0-based) of a challenge with tasks; past the
	// last one when the challenge is done.
	Task int
	// Checked has the checks of the current task that passed on the last
	// verify.
	Checked map[string]bool
}

// Markdown renders the challenge as a markdown document.
func (c *Challenge) Markdown(r Reveal) string {
	return "# " + c.Title + "\n\n" + c.UntitledMarkdown(r)
}

// UntitledMarkdown is Markdown without the title, for screens that show the
// title elsewhere (the TUI keeps it on a line that doesn't scroll).
func (c *Challenge) UntitledMarkdown(r Reveal) string {
	var b strings.Builder
	ns := c.NS()
	if ns == "" {
		ns = "none"
	}
	fmt.Fprintf(&b, "`%s` - **%s** - namespace `%s`", c.ID, c.Type, ns)
	if len(c.Requires) > 0 {
		fmt.Fprintf(&b, " - requires *%s*", strings.Join(c.Requires, ", "))
	}
	if len(c.Tags) > 0 {
		fmt.Fprintf(&b, " - %s", strings.ToUpper(strings.Join(c.Tags, " ")))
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
	if len(c.Tasks) > 0 {
		b.WriteString("\n" + c.tasksMarkdown(r))
	}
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

// tasksMarkdown lists the tasks: done ones by title, the current one with
// its description and its checks as a checklist of subtasks, and the later
// ones by title, locked: their description shows when they unlock. Titles
// must not give the solution away.
func (c *Challenge) tasksMarkdown(r Reveal) string {
	var b strings.Builder
	b.WriteString("## Tasks\n\n")
	for i, t := range c.Tasks {
		switch {
		case i < r.Task:
			fmt.Fprintf(&b, "%s **Task %d: %s**, done\n\n", theme.IconPass, i+1, t.Title)
		case i == r.Task:
			b.WriteString(c.TaskMarkdown(i, r))
		default:
			fmt.Fprintf(&b, "%s Task %d: %s, unlocks when task %d is done\n\n", theme.IconLocked, i+1, t.Title, i)
		}
	}
	return b.String()
}

// TaskMarkdown renders task i (0-based): its description and its checks as
// a checklist of subtasks when it's the current one (r.Task) or done, only
// its title when it's still locked.
func (c *Challenge) TaskMarkdown(i int, r Reveal) string {
	t := c.Tasks[i]
	var b strings.Builder
	fmt.Fprintf(&b, "### Task %d of %d: %s\n\n", i+1, len(c.Tasks), t.Title)
	if i > r.Task {
		fmt.Fprintf(&b, "%s Locked: it unlocks when task %d is done.\n\n", theme.IconLocked, i)
		return b.String()
	}
	b.WriteString(strings.TrimSpace(t.Description) + "\n\n")
	// A task list: ticked once the subtask passed on the last verify (all of
	// them for a done task). The title keeps it apart from a list at the end
	// of the description.
	b.WriteString("**Subtasks**\n\n")
	for _, ck := range t.Checks {
		box := " "
		if i < r.Task || r.Checked[ck.Name] {
			box = "x"
		}
		fmt.Fprintf(&b, "- [%s] %s\n", box, ck.Name)
	}
	b.WriteString("\n")
	return b.String()
}

// SolutionMarkdown is the reference solution: notes, manifests and script,
// task by task for a challenge with tasks.
func (c *Challenge) SolutionMarkdown() string {
	var b strings.Builder
	b.WriteString("## Solution\n\n")
	writeSolution(&b, c.Solution)
	for i, t := range c.Tasks {
		fmt.Fprintf(&b, "### Task %d: %s\n\n", i+1, t.Title)
		writeSolution(&b, t.Solution)
	}
	return b.String()
}

func writeSolution(b *strings.Builder, s Solution) {
	if n := strings.TrimSpace(s.Notes); n != "" {
		b.WriteString(n + "\n\n")
	}
	if m := strings.TrimSpace(s.Manifests); m != "" {
		b.WriteString("```yaml\n" + m + "\n```\n\n")
	}
	if sc := strings.TrimSpace(s.Script); sc != "" {
		b.WriteString("```bash\n" + sc + "\n```\n\n")
	}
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
		fmt.Fprintf(&b, "- **%s** - %s\n  %s\n", d.Title, d.Summary, d.URL)
		if d.Explain != "" {
			fmt.Fprintf(&b, "  `kubectl explain %s`\n", d.Explain)
		}
	}
	return b.String()
}
