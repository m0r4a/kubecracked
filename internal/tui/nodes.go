package tui

// The nodes window: n (alt+n in the shell) lists the cluster's nodes and
// opens a root shell on one of them, for the node troubleshooting challenges.
// The shell command is typed into the embedded shell, so you see (and learn)
// the real command.

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/theme"
)

// nodesPanel is the open nodes window.
type nodesPanel struct {
	nodes   []nodeInfo
	cursor  int
	loading bool
	note    string // shown above the list, e.g. when the API server is down
}

// nodeInfo is what the window shows about a node.
type nodeInfo struct {
	name     string
	roles    string
	status   string   // Ready, NotReady or Unknown
	problems []string // conditions other than Ready that are True, e.g. DiskPressure
	cordoned bool
	kind     bool // a kind node: a Docker container
}

// shellCommand opens a root shell on the node.
func (n nodeInfo) shellCommand() string {
	if n.kind {
		return "docker exec -it " + n.name + " bash"
	}
	return "kubectl debug node/" + n.name + " -it --profile=sysadmin --image=busybox:1.37 -- chroot /host bash"
}

// nodesMsg carries the nodes found by loadNodes.
type nodesMsg struct {
	nodes []nodeInfo
	note  string
}

// openNodes opens the nodes window and starts loading the nodes.
func (m *model) openNodes() tea.Cmd {
	m.nodes = &nodesPanel{loading: true}
	return m.loadNodes()
}

// loadNodes lists the nodes from the API server. When it doesn't answer (a
// challenge may have broken it), kind nodes are still found through Docker.
func (m *model) loadNodes() tea.Cmd {
	kindCluster := strings.TrimPrefix(m.env.Context, "kind-")
	if !strings.HasPrefix(m.env.Context, "kind-") {
		kindCluster = ""
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		list, err := m.r.Kube.Typed.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err == nil {
			nodes := make([]nodeInfo, 0, len(list.Items))
			for _, n := range list.Items {
				nodes = append(nodes, describeNode(n))
			}
			return nodesMsg{nodes: nodes}
		}
		if kindCluster == "" {
			return nodesMsg{note: "the API server doesn't answer: " + oneLine(err.Error())}
		}
		return nodesMsg{nodes: dockerKindNodes(ctx, kindCluster), note: "the API server doesn't answer, so these come from Docker"}
	}
}

func describeNode(n corev1.Node) nodeInfo {
	info := nodeInfo{
		name:     n.Name,
		status:   "Unknown",
		cordoned: n.Spec.Unschedulable,
		kind:     strings.HasPrefix(n.Spec.ProviderID, "kind://"),
	}
	var roles []string
	for label := range n.Labels {
		if role, ok := strings.CutPrefix(label, "node-role.kubernetes.io/"); ok {
			roles = append(roles, role)
		}
	}
	info.roles = strings.Join(roles, ",")
	if info.roles == "" {
		info.roles = "worker"
	}
	for _, c := range n.Status.Conditions {
		switch {
		case c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue:
			info.status = "Ready"
		case c.Type == corev1.NodeReady && c.Status == corev1.ConditionFalse:
			info.status = "NotReady"
		case c.Type != corev1.NodeReady && c.Status == corev1.ConditionTrue:
			info.problems = append(info.problems, string(c.Type))
		}
	}
	return info
}

// dockerKindNodes lists the node containers of a kind cluster.
func dockerKindNodes(ctx context.Context, cluster string) []nodeInfo {
	r := kube.Run(ctx, "", nil, "", "docker", "ps", "--filter", "label=io.x-k8s.kind.cluster="+cluster,
		"--format", `{{.Names}} {{.Label "io.x-k8s.kind.role"}}`)
	var nodes []nodeInfo
	for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		name, role, ok := strings.Cut(line, " ")
		if ok {
			nodes = append(nodes, nodeInfo{name: name, roles: role, status: "Unknown", kind: true})
		}
	}
	return nodes
}

func (m *model) nodesKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := m.nodes
	switch msg.String() {
	case "esc", "q", "n", termKeyNodes:
		m.nodes = nil
		return m, nil
	case "j", "down":
		p.cursor = min(p.cursor+1, max(len(p.nodes)-1, 0))
	case "k", "up":
		p.cursor = max(p.cursor-1, 0)
	case "r":
		p.loading = true
		return m, m.loadNodes()
	}
	if len(p.nodes) == 0 {
		return m, nil
	}
	node := p.nodes[p.cursor]
	switch msg.String() {
	case "c":
		m.setMsg(msgInfo, "copied %s", node.shellCommand())
		return m, tea.SetClipboard(node.shellCommand())
	case "enter":
		m.nodes = nil
		return m, m.runInShell(node.shellCommand())
	}
	return m, nil
}

// runInShell types command into the embedded shell and runs it, opening the
// shell of the selected challenge first if needed.
func (m *model) runInShell(command string) tea.Cmd {
	var cmd tea.Cmd
	if m.term == nil {
		ch := m.selected()
		if ch == nil || !m.hasWorkspace(ch) {
			m.setMsg(msgInfo, "start a challenge to get a shell. Copied: %s", command)
			return tea.SetClipboard(command)
		}
		cmd = m.openTerm(ch)
		if m.term == nil { // openTerm failed and set a message
			return nil
		}
	}
	m.termShown = true
	m.layout()
	m.term.scroll = 0
	m.term.emu.SendText(command + "\r")
	m.setMsg(msgInfo, "running %s · exit returns to your shell", command)
	return cmd
}

// viewNodes renders the nodes window.
func (m *model) viewNodes() string {
	p := m.nodes
	w, h := m.docsSize()
	inner := w - 4
	lines := []string{theme.Accent.Render("Nodes") + theme.Dim.Render(" · a root shell on any node"), ""}
	if p.note != "" {
		lines = append(lines, theme.Warning.Render(lipgloss.NewStyle().Width(inner).Render(p.note)), "")
	}
	switch {
	case p.loading && len(p.nodes) == 0:
		lines = append(lines, theme.Dim.Render("loading…"))
	case len(p.nodes) == 0:
		lines = append(lines, theme.Dim.Render("no nodes found"))
	}
	for i, n := range p.nodes {
		status := theme.Ok.Render(n.status)
		if n.status != "Ready" {
			status = theme.Bad.Render(n.status)
		}
		extra := ""
		if n.cordoned {
			extra += theme.Warning.Render(" cordoned")
		}
		if len(n.problems) > 0 {
			extra += theme.Warning.Render(" " + strings.Join(n.problems, ","))
		}
		name := lipgloss.NewStyle().Foreground(theme.Lilac).Render(fmt.Sprintf("%-36s", truncate(n.name, 36)))
		if i == p.cursor {
			name = lipgloss.NewStyle().Foreground(theme.White).Bold(true).Render(fmt.Sprintf("%-36s", truncate(n.name, 36)))
		}
		line := name + " " + theme.Dim.Render(fmt.Sprintf("%-14s", truncate(n.roles, 14))) + " " + status + extra
		if i == p.cursor {
			line = fillBackground(lipgloss.NewStyle().Width(inner).Render(line), theme.Deep)
		}
		lines = append(lines, line)
	}
	if len(p.nodes) > 0 {
		lines = append(lines, "", theme.Dim.Render("shell: ")+theme.Soft.Render(p.nodes[p.cursor].shellCommand()))
	}
	keys := theme.Accent.Render("enter") + theme.Dim.Render(" shell on the node  ") +
		theme.Accent.Render("c") + theme.Dim.Render(" copy command  ") +
		theme.Accent.Render("r") + theme.Dim.Render(" refresh  ") +
		theme.Accent.Render("esc") + theme.Dim.Render(" close")
	bodyH := h - 2 - 2 // border, then the keys line and the blank line above it
	body := lipgloss.NewStyle().Height(bodyH).MaxHeight(bodyH).Render(strings.Join(lines, "\n"))
	return lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(theme.Violet).
		Padding(0, 1).Width(w).Render(body + "\n\n" + keys)
}
