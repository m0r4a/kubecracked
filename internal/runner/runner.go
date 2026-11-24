// Package runner drives a challenge's lifecycle: setup, workspace, reset.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
	"github.com/m0r4a/kubecracked/internal/store"
	"github.com/m0r4a/kubecracked/internal/verify"
)

// ChallengeLabel marks the namespaces kc creates, with the challenge id as value.
const ChallengeLabel = "kubecracked.dev/challenge"

// Runner starts, verifies and resets challenges.
type Runner struct {
	Catalog *challenge.Catalog
	Kube    *kube.Client
	Store   *store.Store
	Engine  *verify.Engine
	WSRoot  string
}

// DefaultWorkspaceRoot is ~/kubecracked/workspace.
func DefaultWorkspaceRoot() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "kubecracked", "workspace")
}

// New returns a Runner that keeps workspaces under wsRoot.
func New(cat *challenge.Catalog, k *kube.Client, st *store.Store, wsRoot string) *Runner {
	r := &Runner{Catalog: cat, Kube: k, Store: st, WSRoot: wsRoot}
	r.Engine = &verify.Engine{K: k, Workspace: r.Workspace}
	return r
}

// Workspace returns the directory of ch's workspace.
func (r *Runner) Workspace(ch *challenge.Challenge) string {
	return filepath.Join(r.WSRoot, ch.ID)
}

// Env is the environment of ch's scripts and of the TUI shell.
func (r *Runner) Env(ch *challenge.Challenge) []string {
	return ch.Env(r.Workspace(ch))
}

// Log receives progress lines.
type Log func(format string, args ...any)

func nopLog(string, ...any) {}

// Start prepares the cluster and the workspace for ch.
func (r *Runner) Start(ctx context.Context, ch *challenge.Challenge, log Log) error {
	if log == nil {
		log = nopLog
	}
	ns := ch.NS()
	if ns != "" && ch.Setup.ShouldCreateNamespace() {
		log("creating namespace %s", ns)
		if err := r.createNamespace(ctx, ch); err != nil {
			return err
		}
	}
	if err := r.writeWorkspace(ch, log); err != nil {
		return err
	}
	if m := strings.TrimSpace(ch.Setup.Manifests); m != "" {
		log("applying setup manifests")
		if err := r.apply(ctx, ns, m); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}
	for _, w := range ch.Setup.WaitFor {
		log("waiting for %s", w)
		var res kube.Result
		if strings.HasPrefix(w, "pod/") || strings.HasPrefix(w, "pods/") {
			res = r.Kube.Settings.Kubectl(ctx, "", "wait", "-n", ns, "--for=condition=Ready", w, "--timeout=180s")
		} else {
			res = r.Kube.Settings.Kubectl(ctx, "", "rollout", "status", "-n", ns, w, "--timeout=180s")
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("waiting for %s: %s", w, res.Output())
		}
	}
	if s := strings.TrimSpace(ch.Setup.Script); s != "" {
		log("running setup script")
		if res := r.Kube.Settings.Bash(ctx, s, r.Env(ch), r.Workspace(ch)); res.ExitCode != 0 {
			return fmt.Errorf("setup script: %s", res.Output())
		}
	}
	if err := r.Store.MarkStarted(ch.ID); err != nil {
		return err
	}
	return r.Store.SetActive(ch.ID)
}

// createNamespace creates ch's namespace with the challenge label.
func (r *Runner) createNamespace(ctx context.Context, ch *challenge.Challenge) error {
	manifest := fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n  labels:\n    %s: %s\n", ch.NS(), ChallengeLabel, ch.ID)
	if res := r.Kube.Settings.Kubectl(ctx, manifest, "apply", "-f", "-"); res.ExitCode != 0 {
		return fmt.Errorf("creating namespace: %s", res.Output())
	}
	return nil
}

func (r *Runner) apply(ctx context.Context, ns, manifests string) error {
	args := []string{"apply", "-f", "-"}
	if ns != "" {
		args = append(args, "-n", ns)
	}
	if res := r.Kube.Settings.Kubectl(ctx, manifests, args...); res.ExitCode != 0 {
		return errors.New(res.Output())
	}
	return nil
}

// writeWorkspace creates the workspace without clobbering the user's work.
func (r *Runner) writeWorkspace(ch *challenge.Challenge, log Log) error {
	dir := r.Workspace(ch)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	readme := fmt.Sprintf("# %s\n\n> `%s` - difficulty %d/10 - %s - namespace `%s`\n\n%s\n\nVerify with: `kc verify %s`\n",
		ch.Title, ch.ID, ch.Difficulty, ch.Type, orNone(ch.NS()), strings.TrimSpace(ch.Description), ch.ID)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), 0o644); err != nil {
		return err
	}
	write := func(name string, data []byte) error {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		log("workspace: %s", name)
		return os.WriteFile(p, data, 0o644)
	}
	for name, content := range ch.Files {
		if name == "answer.txt" && strings.TrimSpace(content) == "" {
			content = answerHeader
		}
		if err := write(name, []byte(content)); err != nil {
			return err
		}
	}
	if _, ok := ch.Files["solution.yaml"]; !ok && checksSolutionFile(ch) {
		if err := write("solution.yaml", []byte(solutionHeader(ch))); err != nil {
			return err
		}
	}
	if extra, ok := r.Catalog.ExtraFiles(ch); ok {
		err := fs.WalkDir(extra, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := fs.ReadFile(extra, p)
			if err != nil {
				return err
			}
			return write(p, b)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// answerHeader is written into empty answer.txt files; the answer check
// ignores lines starting with #.
const answerHeader = "# Write your answer on the line below. Lines starting with # are ignored.\n"

// commandDriven reports whether a challenge is mainly solved by running
// commands rather than writing manifests.
func commandDriven(ch *challenge.Challenge) bool {
	switch ch.Type {
	case challenge.TypeImperative, challenge.TypeHelm, challenge.TypeRollback, challenge.TypeCleanup, challenge.TypeIncident:
		return true
	}
	return false
}

// checksSolutionFile reports whether a file check reads solution.yaml, which
// makes writing the manifest part of the challenge.
func checksSolutionFile(ch *challenge.Challenge) bool {
	for _, ck := range ch.Checks {
		if ck.Type == challenge.CheckFile && filepath.Clean(ck.Path) == "solution.yaml" {
			return true
		}
	}
	return false
}

func applyCmd(ch *challenge.Challenge, file string) string {
	if ch.NS() == "" {
		return "kubectl apply -f " + file
	}
	return "kubectl apply -f " + file + " -n " + ch.NS()
}

// solutionHeader is the starter solution.yaml of a challenge whose checks read
// it (checksSolutionFile). Other challenges get no generated file: only the
// cluster is checked, so the user creates whatever files they want.
func solutionHeader(ch *challenge.Challenge) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s - %s\n#\n", ch.ID, ch.Title)
	b.WriteString("# Write the manifest(s) for this challenge below (separate several with ---): this file is\n")
	b.WriteString("# checked too. Then apply them:\n")
	fmt.Fprintf(&b, "#   %s\n", applyCmd(ch, "solution.yaml"))
	b.WriteString("# Tip: print a skeleton to start from (append it here with >> solution.yaml):\n")
	b.WriteString("#   kubectl run <name> --image=<image> --dry-run=client -o yaml              (Pods)\n")
	b.WriteString("#   kubectl create <kind> <name> ... --dry-run=client -o yaml                (Deployments, Services, …)\n")
	fmt.Fprintf(&b, "# Verify with v in kc (w keeps verifying while you work), or: kc verify %s\n\n", ch.ID)
	return b.String()
}

// HasMainFile reports whether the challenge has a file that is part of the
// solution: a starter file (answer.txt included) or a checked solution.yaml.
// Without one, the editor key and step are hidden.
func HasMainFile(ch *challenge.Challenge) bool {
	return len(ch.Files) > 0 || checksSolutionFile(ch)
}

// MainFile is the file opened by the editor: a well-known starter file, else
// the first starter file in name order, else solution.yaml.
func (r *Runner) MainFile(ch *challenge.Challenge) string {
	dir := r.Workspace(ch)
	for _, name := range []string{"solution.yaml", "answer.txt", "values.yaml"} {
		if _, ok := ch.Files[name]; ok {
			return filepath.Join(dir, name)
		}
	}
	if names := slices.Sorted(maps.Keys(ch.Files)); len(names) > 0 {
		return filepath.Join(dir, names[0])
	}
	return filepath.Join(dir, "solution.yaml")
}

// Step is one line of the "how to solve" guide.
type Step struct{ Key, Text string }

// Steps tells the user what to do once a challenge is started. The editor
// step comes first only when the challenge provides a file that is part of
// the solution (answer.txt or a starter file) or a file check reads
// solution.yaml; otherwise the checks only look at the cluster, so the guide
// is just the shell and verify.
func (r *Runner) Steps(ch *challenge.Challenge) []Step {
	file := filepath.Base(r.MainFile(ch))
	ns := " ($KC_NS = " + orNone(ch.NS()) + ")"
	verify := Step{"v", "verify (w re-verifies every 5s while you work)"}
	_, answer := ch.Files["answer.txt"]
	switch {
	case answer:
		return []Step{
			{"t", "open a shell in the workspace and investigate with kubectl" + ns},
			{"e", "write your answer in " + file},
			{"v", "verify"},
		}
	case len(ch.Files) > 0:
		use := "use it with kubectl/helm" + ns
		if file == "solution.yaml" {
			use = "run: " + applyCmd(ch, file)
		}
		return []Step{
			{"e", "open " + file + " (provided starter file)"},
			{"t", "open a shell in the workspace and " + use},
			verify,
		}
	case checksSolutionFile(ch):
		return []Step{
			{"e", "write your manifest(s) in solution.yaml (it is checked too)"},
			{"t", "open a shell in the workspace and run: " + applyCmd(ch, "solution.yaml")},
			verify,
		}
	case commandDriven(ch):
		return []Step{{"t", "open a shell in the workspace and solve it with kubectl/helm" + ns}, verify}
	default:
		return []Step{
			{"t", "open a shell in the workspace and create the objects with kubectl" + ns +
				". To start from a manifest: kubectl run/create ... --dry-run=client -o yaml > x.yaml, edit it, kubectl apply -f x.yaml"},
			verify,
		}
	}
}

// Reset deletes everything the challenge (and the user) created.
func (r *Runner) Reset(ctx context.Context, ch *challenge.Challenge, wipeWorkspace bool, log Log) error {
	if log == nil {
		log = nopLog
	}
	var errs []error
	if s := strings.TrimSpace(ch.Cleanup.Script); s != "" {
		log("running cleanup script")
		if res := r.Kube.Settings.Bash(ctx, s, r.Env(ch), ""); res.ExitCode != 0 {
			errs = append(errs, fmt.Errorf("cleanup script: %s", res.Output()))
		}
	}
	errs = append(errs, r.deleteAll(ctx, ch, log)...)
	if wipeWorkspace {
		log("removing workspace")
		if err := os.RemoveAll(r.Workspace(ch)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := r.Store.ClearActive(ch.ID); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// deleteAll uninstalls ch's Helm releases and deletes its cleanup resources
// and namespaces, waiting until they're gone.
func (r *Runner) deleteAll(ctx context.Context, ch *challenge.Challenge, log Log) []error {
	var errs []error
	for _, h := range ch.Cleanup.Helm {
		ns := h.Namespace
		if ns == "" {
			ns = ch.NS()
		}
		log("helm uninstall %s -n %s", h.Release, ns)
		r.Kube.Settings.Helm(ctx, "uninstall", h.Release, "-n", ns, "--ignore-not-found", "--wait")
	}
	// Cluster-scoped objects may be held by finalizers until the namespaced
	// objects using them are gone (a PV bound to a PVC), so request their
	// deletion first, delete the namespaces, then wait for them.
	nsArgs := func(o challenge.ObjectRef) []string {
		if o.Namespace != "" {
			return []string{"-n", o.Namespace}
		}
		return nil
	}
	for _, o := range ch.Cleanup.Resources {
		log("deleting %s/%s", o.Resource, o.Name)
		args := append([]string{"delete", o.Resource, o.Name, "--ignore-not-found", "--wait=false"}, nsArgs(o)...)
		if res := r.Kube.Settings.Kubectl(ctx, "", args...); res.ExitCode != 0 {
			errs = append(errs, errors.New(res.Output()))
		}
	}
	var nss []string
	nss = append(nss, ch.Cleanup.Namespaces...)
	if ch.NS() != "" {
		nss = append(nss, ch.NS())
	}
	for _, ns := range nss {
		log("deleting namespace %s", ns)
		if res := r.Kube.Settings.Kubectl(ctx, "", "delete", "namespace", ns, "--ignore-not-found", "--wait=true", "--timeout=120s"); res.ExitCode != 0 {
			errs = append(errs, errors.New(res.Output()))
		}
	}
	for _, o := range ch.Cleanup.Resources {
		args := append([]string{"wait", "--for=delete", o.Resource + "/" + o.Name, "--timeout=60s"}, nsArgs(o)...)
		if res := r.Kube.Settings.Kubectl(ctx, "", args...); res.ExitCode != 0 && !strings.Contains(res.Stderr, "not found") {
			errs = append(errs, errors.New(res.Output()))
		}
	}
	return errs
}

// ApplySolution applies the reference solution (used by `kc dev test`).
func (r *Runner) ApplySolution(ctx context.Context, ch *challenge.Challenge) error {
	if m := strings.TrimSpace(ch.Solution.Manifests); m != "" {
		if err := r.apply(ctx, ch.NS(), m); err != nil {
			return fmt.Errorf("solution manifests: %w", err)
		}
	}
	if s := strings.TrimSpace(ch.Solution.Script); s != "" {
		if res := r.Kube.Settings.Bash(ctx, s, r.Env(ch), r.Workspace(ch)); res.ExitCode != 0 {
			return fmt.Errorf("solution script: %s", res.Output())
		}
	}
	return nil
}

// Points awarded on completion, reduced by hints and by peeking at the
// solution.
func Points(ch *challenge.Challenge, p store.Progress) int {
	factor := max(1-0.15*float64(p.HintsUsed), 0.4)
	if p.SolutionViewed {
		factor = 0.2
	}
	return max(1, int(math.Round(float64(ch.Points())*factor)))
}

// CleanupBonus is the extra score for a verified cleanup.
func CleanupBonus(ch *challenge.Challenge) int { return ch.Difficulty * 2 }

// VerifyResult bundles a report with what it changed in the store.
type VerifyResult struct {
	Report        verify.Report
	JustCompleted bool
	Points        int
	Tip           string // extra advice for a failed report, e.g. "did you apply pod.yaml?"
}

// Verify runs checks and records the attempt.
func (r *Runner) Verify(ctx context.Context, ch *challenge.Challenge, opts verify.Options) (VerifyResult, error) {
	rep := r.Engine.Verify(ctx, ch, opts)
	var pts int
	done, err := r.Store.RecordAttempt(ch.ID, rep.Passed(), rep.Failed(), len(rep.Results), func(p store.Progress) int {
		pts = Points(ch, p)
		return pts
	})
	if err == nil && rep.Passed() {
		// Solved: the next challenge can start without giving this one up.
		// Its objects stay in the cluster: cleaning up is the user's job (c / r).
		err = r.Store.ClearActive(ch.ID)
	}
	return VerifyResult{Report: rep, JustCompleted: done, Points: pts, Tip: r.applyTip(ch, rep)}, err
}

// applyTip catches a common beginner mistake: objects are missing from the
// cluster while a YAML file in the workspace holds a manifest, so it was
// probably written but never applied.
func (r *Runner) applyTip(ch *challenge.Challenge, rep verify.Report) string {
	if rep.Passed() || commandDriven(ch) {
		return ""
	}
	if !slices.ContainsFunc(rep.Results, objectMissing) {
		return ""
	}
	files := manifestFiles(r.Workspace(ch))
	switch len(files) {
	case 0:
		return ""
	case 1:
		return files[0] + " has a manifest but some objects aren't in the cluster: did you apply it? " + applyCmd(ch, files[0])
	default:
		return strings.Join(files, ", ") + " have manifests but some objects aren't in the cluster: did you apply them? " + applyCmd(ch, "<file>")
	}
}

// objectMissing reports whether a failed check says an object isn't in the
// cluster ("Pod web not found", "no pods found").
func objectMissing(res verify.CheckResult) bool {
	m := res.Message
	if res.Passed {
		return false
	}
	return strings.HasSuffix(m, " not found") || (strings.HasPrefix(m, "no ") && strings.HasSuffix(m, " found"))
}

// manifestFiles lists the top-level .yaml/.yml files in dir that contain a
// `kind:` line outside comments.
func manifestFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		if e.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "kind:") {
				out = append(out, e.Name())
				break
			}
		}
	}
	return out
}

// VerifyCleanup checks that the challenge's resources are gone and awards the
// cleanup bonus.
func (r *Runner) VerifyCleanup(ctx context.Context, ch *challenge.Challenge) (verify.Report, bool, error) {
	rep := r.Engine.VerifyCleanup(ctx, ch, verify.Options{NoWait: true})
	if !rep.Passed() {
		return rep, false, nil
	}
	ok, err := r.Store.MarkCleaned(ch.ID, CleanupBonus(ch))
	return rep, ok, err
}

// TestMode says what SelfTest does between starting and verifying.
type TestMode int

const (
	// TestSolve applies the solution and expects verification to pass.
	TestSolve TestMode = iota
	// TestNegative does nothing and expects verification to fail.
	TestNegative
	// TestSabotage deletes the challenge's namespaces and cleanup resources, as
	// a user taking the shortcut would (no cleanup script), recreates its empty
	// namespace and expects verification to fail. It proves a cleanup
	// challenge can't be solved by deleting the namespace.
	TestSabotage
)

// SelfTest resets, starts, applies the solution (or not, see TestMode),
// verifies and resets again.
func (r *Runner) SelfTest(ctx context.Context, ch *challenge.Challenge, mode TestMode, keep bool, log Log) (verify.Report, error) {
	if err := r.Reset(ctx, ch, true, nil); err != nil {
		log("pre-reset: %v", err)
	}
	// A failed setup or solution can leave the cluster broken (node challenges
	// stop kubelets): reset anyway, so the next challenge starts clean.
	cleanUp := func() {
		if keep {
			return
		}
		if err := r.Reset(ctx, ch, true, nil); err != nil {
			log("post-reset: %v", err)
		}
	}
	if err := r.Start(ctx, ch, log); err != nil {
		cleanUp()
		return verify.Report{}, err
	}
	if mode == TestSabotage {
		if err := errors.Join(r.deleteAll(ctx, ch, nopLog)...); err != nil {
			log("sabotage: %v", err)
		}
		if ch.NS() != "" {
			if err := r.createNamespace(ctx, ch); err != nil {
				cleanUp()
				return verify.Report{}, err
			}
		}
	}
	if mode != TestSolve {
		rep := r.Engine.Verify(ctx, ch, verify.Options{NoWait: true})
		cleanUp()
		return rep, nil
	}
	if err := r.ApplySolution(ctx, ch); err != nil {
		cleanUp()
		return verify.Report{}, err
	}
	rep := r.Engine.Verify(ctx, ch, verify.Options{MinTimeout: 120 * time.Second, StopOnFail: true})
	cleanUp()
	hasCleanup := len(ch.Cleanup.Resources) > 0 || len(ch.Cleanup.Helm) > 0 || len(ch.Cleanup.Checks) > 0
	if keep || !rep.Passed() || !hasCleanup {
		return rep, nil
	}
	cr := r.Engine.VerifyCleanup(ctx, ch, verify.Options{MinTimeout: 30 * time.Second})
	for _, res := range cr.Results {
		if !res.Passed {
			log("cleanup incomplete: %s: %s", res.Name, res.Message)
		}
	}
	return rep, nil
}
