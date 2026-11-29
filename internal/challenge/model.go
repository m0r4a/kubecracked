// Package challenge defines the on-disk challenge format and loads it.
package challenge

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Types of challenge. They only drive presentation and filtering; the checks
// decide what "done" means.
const (
	TypeBuild        = "build"
	TypeFix          = "fix"
	TypeTroubleshoot = "troubleshoot" // find and fix the root cause
	TypeIncident     = "incident"     // restore service now, with the least risky action
	TypeImperative   = "imperative"
	TypeRBAC         = "rbac"
	TypeNetwork      = "network"
	TypeRollback     = "rollback"
	TypeHelm         = "helm"
	TypeCleanup      = "cleanup"
)

// KnownTypes lists every valid challenge type, in display order.
var KnownTypes = []string{TypeBuild, TypeFix, TypeTroubleshoot, TypeIncident, TypeImperative, TypeRBAC, TypeNetwork, TypeRollback, TypeHelm, TypeCleanup}

// KnownTags lists every valid tag. Tags name the certifications a challenge
// prepares for; a closed list keeps them usable as filters.
var KnownTags = []string{"cka", "ckad", "cks"}

// Requirements a cluster/host can satisfy.
const (
	ReqCilium         = "cilium"
	ReqHelm           = "helm"
	ReqMetrics        = "metrics"
	ReqIngress        = "ingress"
	ReqDefaultStorage = "default-storage"
	ReqGatewayAPI     = "gateway-api"
	ReqNodeAccess     = "node-access"
	ReqNodeChanges    = "node-changes"
	ReqMultiWorker    = "multi-worker"
	ReqInternet       = "internet"
	// ReqServiceTopology means Services honour trafficDistribution: kube-proxy does, Cilium only with
	// enable-service-topology (kc cluster up sets it).
	ReqServiceTopology = "service-topology"
)

// KnownRequirements lists every valid value of a challenge's requires field.
var KnownRequirements = []string{ReqCilium, ReqHelm, ReqMetrics, ReqIngress, ReqDefaultStorage, ReqGatewayAPI,
	ReqMultiWorker, ReqInternet, ReqServiceTopology, ReqNodeChanges, ReqNodeAccess}

// RequirementHints explains requirements that need more than "your cluster
// lacks it", shown when one is missing.
var RequirementHints = map[string]string{
	ReqNodeAccess: "node challenges break kubelet, containerd and the control plane on purpose, so they only run " +
		"on kind clusters. To force them on another cluster, set nodeChallenges: true in the config " +
		"(kc config path). Never on a cluster you care about. kc cluster repair undoes what they break.",
	ReqNodeChanges: "these challenges label or taint real nodes, or fill one with CPU requests, while they are " +
		"active, which can leave other workloads Pending. They only run on kind clusters, or with " +
		"nodeChallenges: true in the config (kc config path). Reset undoes the changes.",
	ReqMultiWorker: "needs at least 2 worker nodes (nodes without the node-role.kubernetes.io/control-plane " +
		"label). kc's kind cluster has 2.",
	ReqInternet: "the challenge reaches a public site (a Helm repository, example.com), and kc couldn't " +
		"reach https://example.com from this machine.",
	ReqServiceTopology: "Services must honour trafficDistribution. Cilium ignores it unless it runs with " +
		"loadBalancer.serviceTopology=true (enable-service-topology in ConfigMap cilium-config): kc cluster up " +
		"sets it, so run it again on an older kind cluster.",
}

// Challenge is one challenge.yaml file.
type Challenge struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Category    string            `json:"category"`
	Resource    string            `json:"resource"`
	Resources   []string          `json:"resources,omitempty"`
	Type        string            `json:"type"`
	Difficulty  int               `json:"difficulty"`
	Namespace   *string           `json:"namespace,omitempty"`
	Requires    []string          `json:"requires,omitempty"`
	Prereqs     []string          `json:"prereqs,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Description string            `json:"description"`
	Hints       []string          `json:"hints,omitempty"`
	Docs        []Doc             `json:"docs,omitempty"`
	Setup       Setup             `json:"setup,omitzero"`
	Files       map[string]string `json:"files,omitempty"`
	Solution    Solution          `json:"solution,omitzero"`
	Checks      []Check           `json:"checks,omitempty"`
	// Tasks split a challenge in stages: each one unlocks when the previous
	// one passes. A challenge has either Checks or Tasks.
	Tasks   []Task  `json:"tasks,omitempty"`
	Cleanup Cleanup `json:"cleanup,omitzero"`

	// Dir is the challenge directory inside the challenges FS.
	Dir string `json:"-"`
}

// NS returns the challenge namespace ("" when the challenge has none).
func (c *Challenge) NS() string {
	if c.Namespace != nil {
		return *c.Namespace
	}
	return "kc-" + c.ID
}

// Points is the score for completing the challenge without help.
func (c *Challenge) Points() int { return c.Difficulty * 10 }

// Env is the environment of the challenge's scripts (setup, solution,
// cleanup and script checks), which run in workspace.
func (c *Challenge) Env(workspace string) []string {
	return []string{"KC_ID=" + c.ID, "KC_NS=" + c.NS(), "KC_WORKSPACE=" + workspace}
}

// Setup prepares the cluster when a challenge starts.
type Setup struct {
	// CreateNamespace defaults to true when the challenge has a namespace.
	CreateNamespace *bool  `json:"createNamespace,omitempty"`
	Manifests       string `json:"manifests,omitempty"`
	Script          string `json:"script,omitempty"`
	// WaitFor lists resources ("deployment/web") that must become ready
	// before the challenge is handed to the user.
	WaitFor []string `json:"waitFor,omitempty"`
}

// ShouldCreateNamespace reports whether kc creates the challenge namespace.
func (s Setup) ShouldCreateNamespace() bool {
	return s.CreateNamespace == nil || *s.CreateNamespace
}

// Doc points to official documentation that helps with a challenge.
type Doc struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Summary string `json:"summary,omitempty"`
	// Explain is a kubectl explain path, such as pods.spec.containers.
	Explain string `json:"explain,omitempty"`
}

// docHosts are the sites docs may link to.
var docHosts = []string{"kubernetes.io", "helm.sh", "docs.cilium.io", "gateway-api.sigs.k8s.io"}

// DocsVisible reports whether the docs can be shown. In troubleshoot, incident
// and fix challenges the right doc often names the cause, so they stay hidden
// until the first hint is revealed or the challenge is done.
func (c *Challenge) DocsVisible(hintsUsed int, done bool) bool {
	if c.Type != TypeTroubleshoot && c.Type != TypeIncident && c.Type != TypeFix {
		return true
	}
	return hintsUsed > 0 || done
}

// Task is one stage of a challenge with tasks. Its checks are its subtasks,
// shown as a checklist. Its setup runs when it unlocks.
type Task struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Setup       Setup    `json:"setup,omitzero"`
	Solution    Solution `json:"solution,omitzero"`
	Checks      []Check  `json:"checks"`
}

// ChecksFor returns the checks to verify while task is the current one: that
// task's, or the challenge's own checks when it has no tasks.
func (c *Challenge) ChecksFor(task int) []Check {
	if len(c.Tasks) == 0 {
		return c.Checks
	}
	return c.Tasks[min(task, len(c.Tasks)-1)].Checks
}

// AllChecks returns every check of the challenge: its own and its tasks'.
func (c *Challenge) AllChecks() []Check {
	all := slices.Clone(c.Checks)
	for _, t := range c.Tasks {
		all = append(all, t.Checks...)
	}
	return all
}

// Solution is the reference solution, shown by kc solution and applied by kc dev test.
type Solution struct {
	Notes     string `json:"notes,omitempty"`
	Manifests string `json:"manifests,omitempty"`
	Script    string `json:"script,omitempty"`
}

// Cleanup lists what a reset deletes besides the challenge namespace, and
// what kc cleaned checks.
type Cleanup struct {
	Namespaces []string    `json:"namespaces,omitempty"`
	Resources  []ObjectRef `json:"resources,omitempty"`
	Helm       []HelmRef   `json:"helm,omitempty"`
	Script     string      `json:"script,omitempty"`
	Checks     []Check     `json:"checks,omitempty"`
}

// ObjectRef names a Kubernetes object.
type ObjectRef struct {
	Resource  string `json:"resource"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// HelmRef names a Helm release. An empty Namespace means the challenge namespace.
type HelmRef struct {
	Release   string `json:"release"`
	Namespace string `json:"namespace,omitempty"`
}

// Check types.
const (
	CheckResource = "resource"
	CheckCanI     = "can-i"
	CheckExec     = "exec"
	CheckHelm     = "helm"
	CheckScript   = "script"
	CheckFile     = "file"
	CheckAnswer   = "answer"
)

// Check is a single verification step. Which fields apply depends on Type.
type Check struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Timeout string `json:"timeout,omitempty"`

	// resource / exec / answer.fromResource
	Resource  string      `json:"resource,omitempty"`
	ObjName   string      `json:"objName,omitempty"`
	Namespace *string     `json:"namespace,omitempty"`
	Selector  string      `json:"selector,omitempty"`
	Fields    string      `json:"fieldSelector,omitempty"`
	Match     string      `json:"match,omitempty"` // all (default) | any
	Absent    bool        `json:"absent,omitempty"`
	Count     *Assertion  `json:"count,omitempty"`
	Assert    []Assertion `json:"assert,omitempty"`

	// can-i
	As          string   `json:"as,omitempty"`
	Groups      []string `json:"groups,omitempty"`
	Verb        string   `json:"verb,omitempty"`
	Group       string   `json:"group,omitempty"`
	Subresource string   `json:"subresource,omitempty"`
	Expect      *bool    `json:"expect,omitempty"`

	// exec
	Pod       string     `json:"pod,omitempty"`
	Container string     `json:"container,omitempty"`
	Command   []string   `json:"command,omitempty"`
	Fail      bool       `json:"fail,omitempty"` // command is expected to fail
	Output    *Assertion `json:"output,omitempty"`

	// helm
	Release string `json:"release,omitempty"`
	Query   string `json:"query,omitempty"` // status (default) | history | values | allValues
	// script
	Run string `json:"run,omitempty"`

	// file / answer
	Path         string            `json:"path,omitempty"`
	Select       map[string]string `json:"select,omitempty"` // file: pick the doc whose top-level fields match (kind, metadata.name)
	FromResource *ValueRef         `json:"fromResource,omitempty"`
}

// ValueRef points at a single value inside a live object.
type ValueRef struct {
	Resource  string  `json:"resource"`
	ObjName   string  `json:"objName"`
	Namespace *string `json:"namespace,omitempty"`
	Path      string  `json:"path"`
}

// Assertion compares the values found at Path. At most one operator may be
// set (Validate checks it); with none, the path must resolve to something.
type Assertion struct {
	Path        string   `json:"path,omitempty"`
	Each        bool     `json:"each,omitempty"`
	Equals      any      `json:"equals,omitempty"`
	NotEquals   any      `json:"notEquals,omitempty"`
	Contains    any      `json:"contains,omitempty"`
	NotContains any      `json:"notContains,omitempty"`
	Matches     string   `json:"matches,omitempty"`
	Exists      *bool    `json:"exists,omitempty"`
	Gt          *float64 `json:"gt,omitempty"`
	Gte         *float64 `json:"gte,omitempty"`
	Lt          *float64 `json:"lt,omitempty"`
	Lte         *float64 `json:"lte,omitempty"`
	In          []any    `json:"in,omitempty"`
	Len         *int     `json:"len,omitempty"`
	// Message overrides the failure text (useful to avoid spoilers).
	Message string `json:"message,omitempty"`
}

// Kind returns the check type, which defaults to resource.
func (ck Check) Kind() string {
	if ck.Type == "" {
		return CheckResource
	}
	return ck.Type
}

// TimeoutDuration parses Timeout. It returns 0 when Timeout is empty or invalid.
func (ck Check) TimeoutDuration() time.Duration {
	d, _ := time.ParseDuration(ck.Timeout)
	return d
}

// NamespaceFor resolves a check-level namespace override against the
// challenge namespace.
func NamespaceFor(override *string, ch *Challenge) string {
	if override != nil {
		return *override
	}
	return ch.NS()
}

// Validate returns every problem found in the challenge definition.
func (c *Challenge) Validate() []error {
	var errs []error
	add := func(f string, a ...any) { errs = append(errs, fmt.Errorf("%s: %s", c.ID, fmt.Sprintf(f, a...))) }
	if c.ID == "" {
		add("missing id")
	}
	if c.Title == "" {
		add("missing title")
	}
	if c.Category == "" || c.Resource == "" {
		add("missing category/resource")
	}
	if c.Difficulty < 1 || c.Difficulty > 10 {
		add("difficulty %d out of range 1..10", c.Difficulty)
	}
	if !slices.Contains(KnownTypes, c.Type) {
		add("unknown type %q", c.Type)
	}
	for _, t := range c.Tags {
		if !slices.Contains(KnownTags, t) {
			add("unknown tag %q (known: %s)", t, strings.Join(KnownTags, ", "))
		}
	}
	for _, r := range c.Requires {
		if !slices.Contains(KnownRequirements, r) {
			add("unknown requirement %q", r)
		}
	}
	// Reset deletes these namespaces, so they must belong to kc.
	if ns := c.NS(); ns != "" && !strings.HasPrefix(ns, "kc-") {
		add("namespace %q must start with kc-", ns)
	}
	for _, ns := range c.Cleanup.Namespaces {
		if !strings.HasPrefix(ns, "kc-") {
			add("cleanup namespace %q must start with kc-", ns)
		}
	}
	if strings.TrimSpace(c.Description) == "" {
		add("missing description")
	}
	for _, d := range c.Docs {
		if d.Title == "" || d.URL == "" {
			add("doc %q: needs title and url", d.Title)
			continue
		}
		u, err := url.Parse(d.URL)
		if err != nil || u.Scheme != "https" || !slices.Contains(docHosts, u.Host) {
			add("doc %q: url must be https on %s", d.Title, strings.Join(docHosts, ", "))
		}
	}
	// Starter files are written into the workspace: a path like ../.bashrc
	// would escape it.
	for name := range c.Files {
		if !filepath.IsLocal(name) {
			add("file %q must be a relative path inside the workspace", name)
		}
	}
	switch {
	case len(c.Tasks) > 0 && len(c.Checks) > 0:
		add("has both checks and tasks: put the checks in the tasks")
	case len(c.Tasks) == 0 && len(c.Checks) == 0:
		add("no checks")
	case len(c.Tasks) == 0 && c.Solution.Manifests == "" && c.Solution.Script == "":
		add("no solution")
	}
	scripts := map[string]string{"setup": c.Setup.Script, "solution": c.Solution.Script, "cleanup": c.Cleanup.Script}
	for i, t := range c.Tasks {
		if t.Title == "" || strings.TrimSpace(t.Description) == "" {
			add("task %d: needs a title and a description", i+1)
		}
		if len(t.Checks) == 0 {
			add("task %d: no checks", i+1)
		}
		if t.Solution.Manifests == "" && t.Solution.Script == "" {
			add("task %d: no solution", i+1)
		}
		scripts[fmt.Sprintf("task %d setup", i+1)] = t.Setup.Script
		scripts[fmt.Sprintf("task %d solution", i+1)] = t.Solution.Script
	}
	for _, ck := range slices.Concat(c.AllChecks(), c.Cleanup.Checks) {
		scripts["check "+ck.Name] = ck.Run
	}
	for where, script := range scripts {
		if line := quoteInNodeComment(script); line != "" {
			add("%s: an apostrophe in a comment ends the single-quoted kc_node command early: %q", where, line)
		}
		if line := grepQAfterLogs(script); line != "" {
			add("%s: grep -q after kubectl logs fails under pipefail once the log is long (SIGPIPE); use grep PATTERN > /dev/null: %q", where, line)
		}
	}
	for i, ck := range slices.Concat(c.AllChecks(), c.Cleanup.Checks) {
		if ck.Name == "" {
			add("check %d has no name", i+1)
		}
		for _, p := range ck.problems() {
			add("check %q: %s", ck.Name, p)
		}
	}
	return errs
}

// quoteInNodeComment returns the first comment line, inside a single-quoted
// kc_node command, that has an apostrophe ("doesn't"). The apostrophe closes
// the quote, so the rest of the command runs on the host, or not at all.
func quoteInNodeComment(script string) string {
	inQuote := false
	for _, line := range strings.Split(script, "\n") {
		if !inQuote && !strings.Contains(line, "kc_node") {
			continue
		}
		if inQuote && strings.HasPrefix(strings.TrimSpace(line), "#") && strings.Contains(line, "'") {
			return strings.TrimSpace(line)
		}
		if strings.Count(line, "'")%2 == 1 {
			inQuote = !inQuote
		}
	}
	return ""
}

// logsIntoGrepQ matches `kubectl logs ... | grep -q` on one line.
var logsIntoGrepQ = regexp.MustCompile(`kubectl logs[^|]*\|\s*grep\s+-[a-zA-Z]*q`)

// grepQAfterLogs returns the first line that pipes kubectl logs into grep -q.
// Scripts run with pipefail: grep -q exits at the first match, kubectl gets
// SIGPIPE writing the rest, and the pipe fails with 141 once the log is long.
func grepQAfterLogs(script string) string {
	for _, line := range strings.Split(script, "\n") {
		if logsIntoGrepQ.MatchString(line) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// problems lists what's wrong with a check of its type: an unknown type,
// missing fields, a bad timeout.
func (ck Check) problems() []string {
	var out []string
	missing := func(cond bool, msg string) {
		if cond {
			out = append(out, msg)
		}
	}
	switch ck.Kind() {
	case CheckResource:
		missing(ck.Resource == "", "missing resource")
	case CheckCanI:
		missing(ck.As == "" || ck.Verb == "" || ck.Resource == "" || ck.Expect == nil, "can-i needs as, verb, resource, expect")
	case CheckExec:
		missing((ck.Pod == "" && ck.Selector == "") || len(ck.Command) == 0, "exec needs pod/selector and command")
	case CheckHelm:
		missing(ck.Release == "", "missing release")
	case CheckScript:
		missing(ck.Run == "", "missing run")
	case CheckFile, CheckAnswer:
		missing(ck.Path == "", "missing path")
	default:
		out = append(out, fmt.Sprintf("unknown type %q", ck.Type))
	}
	if ck.Timeout != "" {
		if _, err := time.ParseDuration(ck.Timeout); err != nil {
			out = append(out, fmt.Sprintf("bad timeout %q", ck.Timeout))
		}
	}
	for i, a := range ck.Assert {
		if n := a.operators(); n > 1 {
			out = append(out, fmt.Sprintf("assert %d has %d operators, want at most 1", i+1, n))
		}
	}
	if ck.Count != nil {
		if n := ck.Count.operators(); n > 1 {
			out = append(out, fmt.Sprintf("count has %d operators, want at most 1", n))
		}
		if ck.Count.Len != nil {
			out = append(out, "count: use equals, not len (the count is already a number)")
		}
	}
	if ck.Output != nil {
		if n := ck.Output.operators(); n > 1 {
			out = append(out, fmt.Sprintf("output has %d operators, want at most 1", n))
		}
	}
	return out
}

// operators counts the operators set on a. gt, gte, lt and lte together are
// one operator (a range).
func (a Assertion) operators() int {
	set := []bool{
		a.Equals != nil,
		a.NotEquals != nil,
		a.Contains != nil,
		a.NotContains != nil,
		a.Matches != "",
		a.Exists != nil,
		a.In != nil,
		a.Len != nil,
		a.Gt != nil || a.Gte != nil || a.Lt != nil || a.Lte != nil,
	}
	n := 0
	for _, ok := range set {
		if ok {
			n++
		}
	}
	return n
}
