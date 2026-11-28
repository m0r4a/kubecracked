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
	if err := r.runSetup(ctx, ch, ch.Setup, "setup", log); err != nil {
		return err
	}
	if len(ch.Tasks) > 0 {
		if err := r.startTask(ctx, ch, 0, log); err != nil {
			return err
		}
	}
	if err := r.Store.MarkStarted(ch.ID); err != nil {
		return err
	}
	return r.Store.SetActive(ch.ID)
}

// startTask makes task i (0-based) the current one and runs its setup.
func (r *Runner) startTask(ctx context.Context, ch *challenge.Challenge, i int, log Log) error {
	if err := r.Store.SetTask(ch.ID, i); err != nil {
		return err
	}
	return r.runSetup(ctx, ch, ch.Tasks[i].Setup, fmt.Sprintf("task %d setup", i+1), log)
}

// runSetup applies a setup: its manifests, then waits for its resources,
// then runs its script. what names it in errors ("setup", "task 2 setup").
func (r *Runner) runSetup(ctx context.Context, ch *challenge.Challenge, st challenge.Setup, what string, log Log) error {
	ns := ch.NS()
	if m := strings.TrimSpace(st.Manifests); m != "" {
		log("applying %s manifests", what)
		if err := r.apply(ctx, ns, m); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	for _, w := range st.WaitFor {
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
	if s := strings.TrimSpace(st.Script); s != "" {
		log("running %s script", what)
		if res := r.Kube.Settings.Bash(ctx, s, r.Env(ch), r.Workspace(ch)); res.ExitCode != 0 {
			return fmt.Errorf("%s script: %s", what, res.Output())
		}
	}
	return nil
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
	for _, ck := range ch.AllChecks() {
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

// mainFile is the workspace file the guide names: a well-known starter file,
// else the first starter file in name order, else solution.yaml.
func mainFile(ch *challenge.Challenge) string {
	for _, name := range []string{"solution.yaml", "answer.txt", "values.yaml"} {
		if _, ok := ch.Files[name]; ok {
			return name
		}
	}
	if names := slices.Sorted(maps.Keys(ch.Files)); len(names) > 0 {
		return names[0]
	}
	return "solution.yaml"
}

// Step is one line of the "how to solve" guide.
type Step struct{ Key, Text string }

// Steps tells the user what to do once a challenge is started: open the
// shell, then verify. When the challenge provides a file that is part of the
// solution (answer.txt or a starter file) or a file check reads
// solution.yaml, the shell step names it: it's in the workspace, where the
// shell opens, to edit with any editor.
func (r *Runner) Steps(ch *challenge.Challenge) []Step {
	file := mainFile(ch)
	ns := " ($KC_NS = " + orNone(ch.NS()) + ")"
	verify := Step{Key: "v", Text: "verify"}
	_, answer := ch.Files["answer.txt"]
	switch {
	case answer:
		return []Step{
			{Key: "t", Text: "open a shell in the workspace, investigate with kubectl" + ns + " and write your answer in " + file},
			verify,
		}
	case len(ch.Files) > 0:
		use := "use it with kubectl/helm" + ns
		if file == "solution.yaml" {
			use = "fix it and run: " + applyCmd(ch, file)
		}
		return []Step{
			{Key: "t", Text: "open a shell in the workspace, where " + file + " is waiting (provided starter file), and " + use},
			verify,
		}
	case checksSolutionFile(ch):
		return []Step{
			{Key: "t", Text: "open a shell in the workspace, write your manifest(s) in solution.yaml (it is checked too) and run: " +
				applyCmd(ch, "solution.yaml")},
			verify,
		}
	case commandDriven(ch):
		return []Step{{Key: "t", Text: "open a shell in the workspace and solve it with kubectl/helm" + ns}, verify}
	case ch.Type == challenge.TypeTroubleshoot || ch.Type == challenge.TypeFix:
		return []Step{{Key: "t", Text: "open a shell in the workspace, find what's wrong with kubectl" + ns + " and fix it"}, verify}
	default:
		return []Step{
			{Key: "t", Text: "open a shell in the workspace and create the objects with kubectl" + ns +
				". To start from a manifest: kubectl run/create ... --dry-run=client -o yaml > x.yaml, edit it, kubectl apply -f x.yaml"},
			verify,
		}
	}
}

// StartOver resets ch and sets it up again: same challenge, fresh state. A
// challenge of the running exam stays inactive afterwards, like the rest of
// the exam.
func (r *Runner) StartOver(ctx context.Context, ch *challenge.Challenge, log Log) error {
	if err := r.Reset(ctx, ch, false, log); err != nil {
		return err
	}
	if err := r.Start(ctx, ch, log); err != nil {
		return err
	}
	e, running, err := r.Store.CurrentExam()
	if err != nil || !running || !slices.Contains(e.Challenges, ch.ID) {
		return err
	}
	return r.Store.ClearActive(ch.ID)
}

// ExamTask is how one challenge of an exam went.
type ExamTask struct {
	Challenge *challenge.Challenge
	Passed    bool
}

// ExamResult is how an exam went.
type ExamResult struct {
	Tasks           []ExamTask
	Passed          int
	Score, MaxScore int
}

// GradeExam verifies every challenge of exam e once, records the result and
// ends the exam. Challenges no longer in the catalog are skipped.
func (r *Runner) GradeExam(ctx context.Context, e store.Exam) (ExamResult, error) {
	var res ExamResult
	var passed []string
	for _, id := range e.Challenges {
		ch, ok := r.Catalog.Get(id)
		if !ok {
			continue
		}
		res.MaxScore += ch.Points()
		v, err := r.Verify(ctx, ch, verify.Options{NoWait: true})
		if err != nil {
			return res, err
		}
		ok = v.Report.Passed()
		if ok {
			passed = append(passed, id)
			res.Score += ch.Points()
		}
		res.Tasks = append(res.Tasks, ExamTask{Challenge: ch, Passed: ok})
	}
	res.Passed = len(passed)
	return res, r.Store.EndExam(e.ID, passed, res.Score, res.MaxScore)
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
	// kc did the cleaning, so a completed challenge can't earn the cleanup
	// bonus any more.
	if err := r.Store.MarkCleanedByKC(ch.ID); err != nil {
		errs = append(errs, err)
	}
	if wipeWorkspace {
		log("removing workspace")
		if err := os.RemoveAll(r.Workspace(ch)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := r.Store.ClearActive(ch.ID); err != nil {
		errs = append(errs, err)
	}
	if len(ch.Tasks) > 0 {
		// The cluster no longer has the later tasks' state: start over at the first.
		if err := r.Store.SetTask(ch.ID, 0); err != nil {
			errs = append(errs, err)
		}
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
		if res := r.Kube.Settings.Helm(ctx, "uninstall", h.Release, "-n", ns, "--ignore-not-found", "--wait"); res.ExitCode != 0 {
			errs = append(errs, fmt.Errorf("helm uninstall %s: %s", h.Release, res.Output()))
		}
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
	return r.applySolution(ctx, ch, ch.Solution, "solution")
}

// applySolution applies a solution's manifests, then runs its script. what
// names it in errors ("solution", "task 2 solution").
func (r *Runner) applySolution(ctx context.Context, ch *challenge.Challenge, sol challenge.Solution, what string) error {
	if m := strings.TrimSpace(sol.Manifests); m != "" {
		if err := r.apply(ctx, ch.NS(), m); err != nil {
			return fmt.Errorf("%s manifests: %w", what, err)
		}
	}
	if s := strings.TrimSpace(sol.Script); s != "" {
		if res := r.Kube.Settings.Bash(ctx, s, r.Env(ch), r.Workspace(ch)); res.ExitCode != 0 {
			return fmt.Errorf("%s script: %s", what, res.Output())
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

// LockedBy returns the prereqs of ch that aren't completed yet, or nil when
// locks are off. A challenge already started (bypassing the lock) or
// completed isn't locked any more.
func LockedBy(ch *challenge.Challenge, prog map[string]store.Progress, locksOn bool) []string {
	if p := prog[ch.ID]; !locksOn || p.Started() || p.Done() {
		return nil
	}
	var out []string
	for _, id := range ch.Prereqs {
		if !prog[id].Done() {
			out = append(out, id)
		}
	}
	return out
}

// CleanupBonus is the extra score for a verified cleanup.
func CleanupBonus(ch *challenge.Challenge) int { return ch.Difficulty * 2 }

// VerifyResult bundles a report with what it changed in the store.
type VerifyResult struct {
	Report        verify.Report
	JustCompleted bool
	Points        int
	Tip           string // extra advice for a failed report, e.g. "did you apply pod.yaml?"
	// Unlocked is the task (1-based) this verify unlocked by passing the one
	// before it, or 0.
	Unlocked int
}

// Verify runs checks and records the attempt.
func (r *Runner) Verify(ctx context.Context, ch *challenge.Challenge, opts verify.Options) (VerifyResult, error) {
	task := 0
	if len(ch.Tasks) > 0 {
		p, err := r.Store.Get(ch.ID)
		if err != nil {
			return VerifyResult{}, err
		}
		task = p.Task
	}
	rep := r.Engine.VerifyChecks(ctx, ch, ch.ChecksFor(task), opts)
	if rep.Passed() && task < len(ch.Tasks)-1 {
		// A task passed, not the challenge: unlock the next one.
		if _, err := r.Store.RecordAttempt(ch.ID, false, 0, len(rep.Results), nil); err != nil {
			return VerifyResult{}, err
		}
		if err := r.startTask(ctx, ch, task+1, nopLog); err != nil {
			return VerifyResult{Report: rep}, err
		}
		return VerifyResult{Report: rep, Unlocked: task + 2}, nil
	}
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
	if !slices.ContainsFunc(rep.Results, func(res verify.CheckResult) bool { return res.Missing }) {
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
// cleanup bonus, unless kc deleted them (see store.Progress.CleanedByKC).
func (r *Runner) VerifyCleanup(ctx context.Context, ch *challenge.Challenge) (verify.Report, bool, error) {
	rep := r.Engine.VerifyCleanup(ctx, ch, verify.Options{NoWait: true})
	if !rep.Passed() {
		return rep, false, nil
	}
	ok, err := r.Store.MarkCleaned(ch.ID, CleanupBonus(ch))
	return rep, ok, err
}

// solveAndVerify applies the reference solution and verifies it. With tasks
// it does so task by task, unlocking each next one as a user would, and the
// report has every task's results, named "task N: ...".
func (r *Runner) solveAndVerify(ctx context.Context, ch *challenge.Challenge) (verify.Report, error) {
	opts := verify.Options{MinTimeout: 120 * time.Second, StopOnFail: true}
	if len(ch.Tasks) == 0 {
		if err := r.ApplySolution(ctx, ch); err != nil {
			return verify.Report{}, err
		}
		return r.Engine.VerifyChecks(ctx, ch, ch.Checks, opts), nil
	}
	all := verify.Report{ChallengeID: ch.ID}
	for i, t := range ch.Tasks {
		if i > 0 {
			if err := r.startTask(ctx, ch, i, nopLog); err != nil {
				return verify.Report{}, err
			}
		}
		if err := r.applySolution(ctx, ch, t.Solution, fmt.Sprintf("task %d solution", i+1)); err != nil {
			return verify.Report{}, err
		}
		rep := r.Engine.VerifyChecks(ctx, ch, t.Checks, opts)
		for _, res := range rep.Results {
			res.Name = fmt.Sprintf("task %d: %s", i+1, res.Name)
			all.Results = append(all.Results, res)
		}
		all.Duration += rep.Duration
		if !rep.Passed() {
			break
		}
	}
	return all, nil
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
		// With tasks, the first one must fail: the others aren't set up yet.
		rep := r.Engine.VerifyChecks(ctx, ch, ch.ChecksFor(0), verify.Options{NoWait: true})
		cleanUp()
		return rep, nil
	}
	rep, err := r.solveAndVerify(ctx, ch)
	cleanUp()
	if err != nil {
		return verify.Report{}, err
	}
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
