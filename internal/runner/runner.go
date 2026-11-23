// Package runner drives a challenge's lifecycle: setup, workspace, reset.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

const ChallengeLabel = "kubecracked.dev/challenge"

type Runner struct {
	Catalog *challenge.Catalog
	Kube    *kube.Client
	Store   *store.Store
	Engine  *verify.Engine
	WSRoot  string
}

func DefaultWorkspaceRoot() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "kubecracked", "workspace")
}

func New(cat *challenge.Catalog, k *kube.Client, st *store.Store, wsRoot string) *Runner {
	r := &Runner{Catalog: cat, Kube: k, Store: st, WSRoot: wsRoot}
	r.Engine = &verify.Engine{K: k, Workspace: r.Workspace}
	return r
}

func (r *Runner) Workspace(ch *challenge.Challenge) string {
	return filepath.Join(r.WSRoot, ch.ID)
}

// Env is passed to setup/solution/cleanup scripts.
func (r *Runner) Env(ch *challenge.Challenge) []string {
	return []string{"KC_ID=" + ch.ID, "KC_NS=" + ch.NS(), "KC_WORKSPACE=" + r.Workspace(ch)}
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
		manifest := fmt.Sprintf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n  labels:\n    %s: %s\n", ns, ChallengeLabel, ch.ID)
		if res := kube.Kubectl(ctx, manifest, "apply", "-f", "-"); res.ExitCode != 0 {
			return fmt.Errorf("creating namespace: %s", res.Output())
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
			res = kube.Kubectl(ctx, "", "wait", "-n", ns, "--for=condition=Ready", w, "--timeout=180s")
		} else {
			res = kube.Kubectl(ctx, "", "rollout", "status", "-n", ns, w, "--timeout=180s")
		}
		if res.ExitCode != 0 {
			return fmt.Errorf("waiting for %s: %s", w, res.Output())
		}
	}
	if s := strings.TrimSpace(ch.Setup.Script); s != "" {
		log("running setup script")
		if res := kube.Bash(ctx, s, r.Env(ch), r.Workspace(ch)); res.ExitCode != 0 {
			return fmt.Errorf("setup script: %s", res.Output())
		}
	}
	return r.Store.MarkStarted(ch.ID)
}

func (r *Runner) apply(ctx context.Context, ns, manifests string) error {
	args := []string{"apply", "-f", "-"}
	if ns != "" {
		args = append(args, "-n", ns)
	}
	if res := kube.Kubectl(ctx, manifests, args...); res.ExitCode != 0 {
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
	readme := fmt.Sprintf("# %s\n\n> `%s` · difficulty %d/10 · %s · namespace `%s`\n\n%s\n\nVerify with: `kc verify %s`\n",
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
	if len(ch.Files) == 0 {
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
	case challenge.TypeImperative, challenge.TypeHelm, challenge.TypeRollback, challenge.TypeCleanup:
		return true
	}
	return false
}

func applyCmd(ch *challenge.Challenge) string {
	if ch.NS() == "" {
		return "kubectl apply -f solution.yaml"
	}
	return "kubectl apply -f solution.yaml -n " + ch.NS()
}

// solutionHeader is the starter solution.yaml for challenges without files.
func solutionHeader(ch *challenge.Challenge) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s · %s\n#\n", ch.ID, ch.Title)
	if commandDriven(ch) {
		b.WriteString("# This challenge is meant to be solved with commands (kubectl/helm), not by writing YAML.\n")
		b.WriteString("# Press t in kc to open a shell here ($KC_NS holds the namespace). Use this file for notes\n")
		b.WriteString("# or for any manifest you want to keep.\n")
	} else {
		b.WriteString("# Write the manifest(s) for this challenge below (separate several with ---), then apply them:\n")
		fmt.Fprintf(&b, "#   %s\n", applyCmd(ch))
		b.WriteString("# Tip: `kubectl create <kind> ... --dry-run=client -o yaml` prints a skeleton to start from.\n")
	}
	fmt.Fprintf(&b, "# Verify with v in kc (w keeps verifying while you work), or: kc verify %s\n\n", ch.ID)
	return b.String()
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
	names := make([]string, 0, len(ch.Files))
	for name := range ch.Files {
		names = append(names, name)
	}
	if len(names) > 0 {
		slices.Sort(names)
		return filepath.Join(dir, names[0])
	}
	return filepath.Join(dir, "solution.yaml")
}

// Step is one line of the "how to solve" guide.
type Step struct{ Key, Text string }

// Steps tells the user what to do once a challenge is started.
func (r *Runner) Steps(ch *challenge.Challenge) []Step {
	file := filepath.Base(r.MainFile(ch))
	_, answer := ch.Files["answer.txt"]
	switch {
	case answer:
		return []Step{
			{"t", "open a shell in the workspace and investigate with kubectl ($KC_NS = " + orNone(ch.NS()) + ")"},
			{"e", "write your answer in " + file},
			{"v", "verify"},
		}
	case commandDriven(ch):
		return []Step{
			{"t", "open a shell in the workspace and solve it with kubectl/helm ($KC_NS = " + orNone(ch.NS()) + ")"},
			{"v", "verify (w re-verifies every 5s while you work)"},
			{"e", "optional: " + file + " for notes or manifests"},
		}
	default:
		apply := "kubectl apply -f " + file
		if ch.NS() != "" {
			apply += " -n " + ch.NS()
		}
		edit := "write your manifest(s) in " + file
		if _, starter := ch.Files[file]; starter {
			edit = "open " + file + " (provided starter file)"
		}
		return []Step{
			{"e", edit},
			{"t", "open a shell in the workspace and run: " + apply},
			{"v", "verify (w re-verifies every 5s while you work)"},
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
		if res := kube.Bash(ctx, s, r.Env(ch), ""); res.ExitCode != 0 {
			errs = append(errs, fmt.Errorf("cleanup script: %s", res.Output()))
		}
	}
	for _, h := range ch.Cleanup.Helm {
		ns := h.Namespace
		if ns == "" {
			ns = ch.NS()
		}
		log("helm uninstall %s -n %s", h.Release, ns)
		kube.Helm(ctx, "uninstall", h.Release, "-n", ns, "--ignore-not-found", "--wait")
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
		if res := kube.Kubectl(ctx, "", args...); res.ExitCode != 0 {
			errs = append(errs, errors.New(res.Output()))
		}
	}
	nss := append([]string{}, ch.Cleanup.Namespaces...)
	if ch.NS() != "" {
		nss = append(nss, ch.NS())
	}
	for _, ns := range nss {
		log("deleting namespace %s", ns)
		if res := kube.Kubectl(ctx, "", "delete", "namespace", ns, "--ignore-not-found", "--wait=true", "--timeout=120s"); res.ExitCode != 0 {
			errs = append(errs, errors.New(res.Output()))
		}
	}
	for _, o := range ch.Cleanup.Resources {
		args := append([]string{"wait", "--for=delete", o.Resource + "/" + o.Name, "--timeout=60s"}, nsArgs(o)...)
		if res := kube.Kubectl(ctx, "", args...); res.ExitCode != 0 && !strings.Contains(res.Stderr, "not found") {
			errs = append(errs, errors.New(res.Output()))
		}
	}
	if wipeWorkspace {
		log("removing workspace")
		if err := os.RemoveAll(r.Workspace(ch)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ApplySolution applies the reference solution (used by `kc dev test`).
func (r *Runner) ApplySolution(ctx context.Context, ch *challenge.Challenge) error {
	if m := strings.TrimSpace(ch.Solution.Manifests); m != "" {
		if err := r.apply(ctx, ch.NS(), m); err != nil {
			return fmt.Errorf("solution manifests: %w", err)
		}
	}
	if s := strings.TrimSpace(ch.Solution.Script); s != "" {
		if res := kube.Bash(ctx, s, r.Env(ch), r.Workspace(ch)); res.ExitCode != 0 {
			return fmt.Errorf("solution script: %s", res.Output())
		}
	}
	return nil
}

// Points awarded on completion, reduced by hints and by peeking at the
// solution.
func Points(ch *challenge.Challenge, p store.Progress) int {
	factor := 1 - 0.15*float64(p.HintsUsed)
	factor = math.Max(factor, 0.4)
	if p.SolutionViewed {
		factor = 0.2
	}
	return max(1, int(math.Round(float64(ch.Points())*factor)))
}

func CleanupBonus(ch *challenge.Challenge) int { return ch.Difficulty * 2 }

// VerifyResult bundles a report with what it changed in the store.
type VerifyResult struct {
	Report        verify.Report
	JustCompleted bool
	Points        int
}

// Verify runs checks and records the attempt.
func (r *Runner) Verify(ctx context.Context, ch *challenge.Challenge, opts verify.Options) (VerifyResult, error) {
	rep := r.Engine.Verify(ctx, ch, opts)
	var pts int
	done, err := r.Store.RecordAttempt(ch.ID, rep.Passed(), rep.Failed(), len(rep.Results), func(p store.Progress) int {
		pts = Points(ch, p)
		return pts
	})
	return VerifyResult{Report: rep, JustCompleted: done, Points: pts}, err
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

// SelfTest resets, starts, applies the solution, verifies and resets again.
// With negative it skips the solution and expects verification to fail.
func (r *Runner) SelfTest(ctx context.Context, ch *challenge.Challenge, keep, negative bool, log Log) (verify.Report, error) {
	if err := r.Reset(ctx, ch, true, nil); err != nil {
		log("pre-reset: %v", err)
	}
	if err := r.Start(ctx, ch, log); err != nil {
		return verify.Report{}, err
	}
	if negative {
		rep := r.Engine.Verify(ctx, ch, verify.Options{NoWait: true})
		if !keep {
			if err := r.Reset(ctx, ch, true, nil); err != nil {
				log("post-reset: %v", err)
			}
		}
		return rep, nil
	}
	if err := r.ApplySolution(ctx, ch); err != nil {
		return verify.Report{}, err
	}
	rep := r.Engine.Verify(ctx, ch, verify.Options{MinTimeout: 120 * time.Second, StopOnFail: true})
	if !keep {
		if err := r.Reset(ctx, ch, true, nil); err != nil {
			log("post-reset: %v", err)
		}
		if rep.Passed() && (len(ch.Cleanup.Resources) > 0 || len(ch.Cleanup.Helm) > 0 || len(ch.Cleanup.Checks) > 0) {
			if cr := r.Engine.VerifyCleanup(ctx, ch, verify.Options{MinTimeout: 30 * time.Second}); !cr.Passed() {
				for _, res := range cr.Results {
					if !res.Passed {
						log("cleanup incomplete: %s: %s", res.Name, res.Message)
					}
				}
			}
		}
	}
	return rep, nil
}
