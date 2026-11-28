// Package verify runs a challenge's checks against the live cluster.
package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/m0r4a/kubecracked/internal/challenge"
	"github.com/m0r4a/kubecracked/internal/kube"
)

// CheckResult is the outcome of a single check.
type CheckResult struct {
	Name    string
	Passed  bool
	Message string
	// Missing is set when the check failed because the object it looks at
	// isn't in the cluster (not applied yet, or deleted).
	Missing bool
}

// Report is the outcome of verifying a challenge.
type Report struct {
	ChallengeID string
	Results     []CheckResult
	Duration    time.Duration
}

// Passed reports whether every check passed. An empty report never passes.
func (r Report) Passed() bool {
	if len(r.Results) == 0 {
		return false
	}
	for _, c := range r.Results {
		if !c.Passed {
			return false
		}
	}
	return true
}

// Failed returns the number of failed checks.
func (r Report) Failed() int {
	n := 0
	for _, c := range r.Results {
		if !c.Passed {
			n++
		}
	}
	return n
}

// Options tune how Verify runs the checks.
type Options struct {
	// MinTimeout raises every check's timeout to at least this value; checks
	// are retried until they pass or time out.
	MinTimeout time.Duration
	// NoWait ignores per-check timeouts: every check runs once. Interactive
	// verification uses it so failures come back immediately.
	NoWait bool
	// StopOnFail skips the remaining checks after the first failure.
	StopOnFail bool
}

// Engine runs checks against the cluster K. Workspace returns the directory
// of a challenge's workspace, where file, answer and script checks run.
type Engine struct {
	K         *kube.Client
	Workspace func(ch *challenge.Challenge) string
}

// VerifyChecks runs the given checks of ch: its own, or one task's.
func (e *Engine) VerifyChecks(ctx context.Context, ch *challenge.Challenge, checks []challenge.Check, opts Options) Report {
	return e.run(ctx, ch, checks, opts)
}

// Built-in cleanup checks are named "<object> deleted" or "<release>
// uninstalled".
const (
	deletedSuffix     = " deleted"
	uninstalledSuffix = " uninstalled"
)

// LeftoverName names what a failed cleanup check found: the object of a
// built-in check ("namespace kc-x"), or the check's name for the others.
func LeftoverName(res CheckResult) string {
	return strings.TrimSuffix(strings.TrimSuffix(res.Name, deletedSuffix), uninstalledSuffix)
}

// VerifyCleanup checks that everything the challenge created is gone.
func (e *Engine) VerifyCleanup(ctx context.Context, ch *challenge.Challenge, opts Options) Report {
	var nss []string
	if ch.NS() != "" {
		nss = append(nss, ch.NS())
	}
	nss = append(nss, ch.Cleanup.Namespaces...)

	var checks []challenge.Check
	for _, ns := range nss {
		checks = append(checks, challenge.Check{Name: "namespace " + ns + deletedSuffix, Resource: "namespaces", ObjName: ns, Absent: true})
	}
	for _, r := range ch.Cleanup.Resources {
		ns := r.Namespace
		checks = append(checks, challenge.Check{Name: r.Resource + "/" + r.Name + deletedSuffix, Resource: r.Resource, ObjName: r.Name, Namespace: &ns, Absent: true})
	}
	for _, h := range ch.Cleanup.Helm {
		ns := h.Namespace
		if ns == "" {
			ns = ch.NS()
		}
		checks = append(checks, challenge.Check{Name: "helm release " + h.Release + uninstalledSuffix, Type: challenge.CheckHelm, Release: h.Release, Namespace: &ns, Absent: true})
	}
	checks = append(checks, ch.Cleanup.Checks...)
	if len(checks) == 0 {
		// No namespace and no cleanup block: the challenge leaves nothing
		// behind. Report a pass, since an empty report counts as a failure.
		return Report{ChallengeID: ch.ID, Results: []CheckResult{{Name: "nothing to clean up", Passed: true}}}
	}
	return e.run(ctx, ch, checks, opts)
}

func (e *Engine) run(ctx context.Context, ch *challenge.Challenge, checks []challenge.Check, opts Options) Report {
	start := time.Now()
	rep := Report{ChallengeID: ch.ID}
	for _, ck := range checks {
		timeout := max(ck.TimeoutDuration(), opts.MinTimeout)
		if opts.NoWait {
			timeout = 0
		}
		deadline := time.Now().Add(timeout)
		var res CheckResult
		for {
			res = e.runOne(ctx, ch, ck)
			if res.Passed || time.Now().After(deadline) || ctx.Err() != nil {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
		rep.Results = append(rep.Results, res)
		if !res.Passed && opts.StopOnFail {
			break
		}
	}
	rep.Duration = time.Since(start)
	return rep
}

func (e *Engine) runOne(ctx context.Context, ch *challenge.Challenge, ck challenge.Check) (res CheckResult) {
	res.Name = ck.Name
	defer func() {
		if r := recover(); r != nil {
			res.Passed, res.Message = false, fmt.Sprintf("internal error: %v", r)
		}
	}()
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var msg string
	switch ck.Kind() {
	case challenge.CheckResource:
		msg, res.Missing = e.checkResource(cctx, ch, ck)
	case challenge.CheckCanI:
		msg = e.checkCanI(cctx, ch, ck)
	case challenge.CheckExec:
		msg, res.Missing = e.checkExec(cctx, ch, ck)
	case challenge.CheckHelm:
		msg = e.checkHelm(cctx, ch, ck)
	case challenge.CheckScript:
		msg = e.checkScript(cctx, ch, ck)
	case challenge.CheckFile:
		msg = e.checkFile(ch, ck)
	case challenge.CheckAnswer:
		msg = e.checkAnswer(cctx, ch, ck)
	default:
		msg = "unknown check type " + ck.Type
	}
	res.Passed = msg == ""
	res.Message = msg
	return res
}

// checkResource also reports whether it failed because the object isn't in
// the cluster.
func (e *Engine) checkResource(ctx context.Context, ch *challenge.Challenge, ck challenge.Check) (msg string, missing bool) {
	m, err := e.K.Resolve(ck.Resource)
	if err != nil {
		if ck.Absent {
			return "", false // the type doesn't even exist
		}
		return fmt.Sprintf("resource type %q not found in cluster", ck.Resource), false
	}
	ns := challenge.NamespaceFor(ck.Namespace, ch)
	what := ck.Resource
	if ck.ObjName != "" {
		what = m.Kind + " " + ck.ObjName
	}

	var objs []unstructured.Unstructured
	if ck.ObjName != "" {
		o, err := e.K.Get(ctx, m, ns, ck.ObjName)
		switch {
		case apierrors.IsNotFound(err):
		case err != nil:
			return err.Error(), false
		default:
			if ck.Absent && o.GetDeletionTimestamp() != nil {
				return what + " is still terminating", false
			}
			objs = append(objs, *o)
		}
	} else {
		objs, err = e.K.List(ctx, m, ns, ck.Selector, ck.Fields)
		if err != nil {
			return err.Error(), false
		}
	}

	if ck.Absent {
		if len(objs) > 0 {
			if ck.ObjName != "" {
				return what + " still exists", false
			}
			return fmt.Sprintf("%d %s still exist", len(objs), ck.Resource), false
		}
		return "", false
	}
	if ck.Count != nil {
		msg := EvaluateValues([]any{len(objs)}, withLabel(*ck.Count, "count of "+ck.Resource))
		if msg != "" || len(objs) == 0 {
			return msg, false
		}
	}
	if len(objs) == 0 {
		if ck.ObjName != "" {
			return what + " not found", true
		}
		return "no " + ck.Resource + " found", true
	}

	// Name the object in the message when there are several.
	check := func(o unstructured.Unstructured) string {
		msg := evalAll(o.Object, ck.Assert)
		if msg != "" && len(objs) > 1 {
			msg = o.GetName() + ": " + msg
		}
		return msg
	}
	if ck.Match == "any" {
		var firstFail string
		for _, o := range objs {
			msg := check(o)
			if msg == "" {
				return "", false
			}
			if firstFail == "" {
				firstFail = msg
			}
		}
		return "none matched: " + firstFail, false
	}
	for _, o := range objs {
		if msg := check(o); msg != "" {
			return msg, false
		}
	}
	return "", false
}

func withLabel(a challenge.Assertion, label string) challenge.Assertion {
	if a.Path == "" && a.Message == "" {
		// EvaluateValues uses the path as label.
		a.Path = label
	}
	return a
}

func evalAll(obj any, asserts []challenge.Assertion) string {
	for _, a := range asserts {
		if msg := Evaluate(obj, a); msg != "" {
			return msg
		}
	}
	return ""
}

func (e *Engine) checkCanI(ctx context.Context, ch *challenge.Challenge, ck challenge.Check) string {
	ns := challenge.NamespaceFor(ck.Namespace, ch)
	groups := slices.Clone(ck.Groups) // appending must not touch the catalog's slice
	if strings.HasPrefix(ck.As, "system:serviceaccount:") {
		parts := strings.Split(ck.As, ":")
		if len(parts) == 4 {
			groups = append(groups, "system:serviceaccounts", "system:serviceaccounts:"+parts[2], "system:authenticated")
		}
	}
	sar := &authv1.SubjectAccessReview{Spec: authv1.SubjectAccessReviewSpec{
		User:   ck.As,
		Groups: groups,
		ResourceAttributes: &authv1.ResourceAttributes{
			Namespace:   ns,
			Verb:        ck.Verb,
			Group:       ck.Group,
			Resource:    ck.Resource,
			Subresource: ck.Subresource,
			Name:        ck.ObjName,
		},
	}}
	out, err := e.K.Typed.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return err.Error()
	}
	want := *ck.Expect
	if out.Status.Allowed != want {
		target := ck.Resource
		if ck.Subresource != "" {
			target += "/" + ck.Subresource
		}
		where := "cluster-wide"
		if ns != "" {
			where = "in " + ns
		}
		if want {
			return fmt.Sprintf("%s cannot %s %s %s", ck.As, ck.Verb, target, where)
		}
		return fmt.Sprintf("%s can %s %s %s, but should not", ck.As, ck.Verb, target, where)
	}
	return ""
}

// checkExec also reports whether it failed because the Pod isn't in the
// cluster.
func (e *Engine) checkExec(ctx context.Context, ch *challenge.Challenge, ck challenge.Check) (msg string, missing bool) {
	ns := challenge.NamespaceFor(ck.Namespace, ch)
	pod := ck.Pod
	podM, err := e.K.Resolve("pods")
	if err != nil {
		return err.Error(), false
	}
	// Make sure the pod is up first, otherwise a "must fail" check would pass
	// just because the pod isn't there.
	if pod == "" {
		pods, err := e.K.List(ctx, podM, ns, ck.Selector, "status.phase=Running")
		if err != nil {
			return err.Error(), false
		}
		if len(pods) == 0 {
			return "no running pod matches " + ck.Selector, false
		}
		pod = pods[0].GetName()
	} else {
		o, err := e.K.Get(ctx, podM, ns, pod)
		if apierrors.IsNotFound(err) {
			return "pod " + pod + " not found", true
		}
		if err != nil {
			return err.Error(), false
		}
		if phase, _, _ := unstructured.NestedString(o.Object, "status", "phase"); phase != "Running" {
			return "pod " + pod + " is not Running (" + phase + ")", false
		}
	}
	args := []string{"exec", "-n", ns, pod}
	if ck.Container != "" {
		args = append(args, "-c", ck.Container)
	}
	args = append(args, "--")
	args = append(args, ck.Command...)
	r := e.K.Settings.Kubectl(ctx, "", args...)
	if ck.Fail {
		// A "must fail" check only means something if the command ran. If
		// kubectl itself failed (missing binary, wrong container, API error),
		// the traffic test never happened.
		if kubectlFailed(r) {
			return "could not run the test: " + short(lastLine(r.Output())), false
		}
		if r.ExitCode == 0 {
			return fmt.Sprintf("`%s` from %s succeeded, but it should fail", strings.Join(ck.Command, " "), pod), false
		}
	} else if r.ExitCode != 0 {
		return fmt.Sprintf("`%s` from %s failed: %s", strings.Join(ck.Command, " "), pod, short(lastLine(r.Output()))), false
	}
	if ck.Output != nil {
		if msg := EvaluateValues([]any{strings.TrimSpace(r.Stdout)}, withLabel(*ck.Output, "output")); msg != "" {
			return msg, false
		}
	}
	return "", false
}

// kubectlFailed reports whether kubectl exec failed before or instead of
// running the command. Errors from the command itself (busybox wget writes
// "wget: ...") come through as "command terminated with exit code N".
func kubectlFailed(r kube.Result) bool {
	stderr := strings.TrimSpace(r.Stderr)
	return r.ExitCode == -1 || strings.HasPrefix(stderr, "error:") || strings.HasPrefix(stderr, "Error from server")
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func (e *Engine) checkHelm(ctx context.Context, ch *challenge.Challenge, ck challenge.Check) string {
	ns := challenge.NamespaceFor(ck.Namespace, ch)
	var args []string
	switch ck.Query {
	case "", "status":
		args = []string{"status", ck.Release}
	case "history":
		args = []string{"history", ck.Release, "--max", "100"}
	case "values":
		args = []string{"get", "values", ck.Release}
	case "allValues":
		args = []string{"get", "values", ck.Release, "--all"}
	default:
		return "unknown helm query " + ck.Query
	}
	r := e.K.Settings.Helm(ctx, append(args, "-n", ns, "-o", "json")...)
	notFound := r.ExitCode != 0 && strings.Contains(strings.ToLower(r.Stderr), "not found")
	if ck.Absent {
		if notFound {
			return ""
		}
		if r.ExitCode == 0 {
			return "helm release " + ck.Release + " still installed in " + ns
		}
		return short(r.Output())
	}
	if notFound {
		return "helm release " + ck.Release + " not found in " + ns
	}
	if r.ExitCode != 0 {
		return short(r.Output())
	}
	var obj any
	if err := json.Unmarshal([]byte(r.Stdout), &obj); err != nil {
		return "could not parse helm output: " + err.Error()
	}
	if ck.Query == "history" {
		obj = map[string]any{"items": obj}
	}
	if obj == nil {
		obj = map[string]any{}
	}
	return evalAll(obj, ck.Assert)
}

func (e *Engine) checkScript(ctx context.Context, ch *challenge.Challenge, ck challenge.Check) string {
	r := e.K.Settings.Bash(ctx, ck.Run, ch.Env(e.Workspace(ch)), e.Workspace(ch))
	if r.ExitCode != 0 {
		// Output falls back to the error ("exit status 3") when the script
		// printed nothing.
		return short(lastLine(r.Output()))
	}
	return ""
}

// checkFile asserts on a YAML/JSON file in the workspace. With Select, the
// first document whose fields match is used.
func (e *Engine) checkFile(ch *challenge.Challenge, ck challenge.Check) string {
	p := filepath.Join(e.Workspace(ch), ck.Path)
	b, err := os.ReadFile(p)
	if err != nil {
		return "cannot read " + ck.Path + " in the workspace"
	}
	docs := splitYAML(string(b))
	var picked any
	for _, d := range docs {
		var obj any
		if err := yaml.Unmarshal([]byte(d), &obj); err != nil {
			return fmt.Sprintf("%s: invalid YAML: %v", ck.Path, err)
		}
		if obj == nil {
			continue
		}
		if matchesSelect(obj, ck.Select) {
			picked = obj
			break
		}
	}
	if picked == nil {
		if len(ck.Select) > 0 {
			return fmt.Sprintf("%s: no document matches %v", ck.Path, ck.Select)
		}
		return ck.Path + " is empty"
	}
	return evalAll(picked, ck.Assert)
}

func splitYAML(s string) []string {
	var docs []string
	var cur []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimRight(line, " \t\r") == "---" {
			docs = append(docs, strings.Join(cur, "\n"))
			cur = nil
			continue
		}
		cur = append(cur, line)
	}
	return append(docs, strings.Join(cur, "\n"))
}

func matchesSelect(obj any, sel map[string]string) bool {
	for path, want := range sel {
		vals, err := Extract(obj, "."+strings.TrimPrefix(path, "."))
		if err != nil || len(vals) == 0 || str(agg(vals)) != want {
			return false
		}
	}
	return true
}

// checkAnswer compares the content of a workspace file with either a fixed
// assertion or a value read from the cluster.
func (e *Engine) checkAnswer(ctx context.Context, ch *challenge.Challenge, ck challenge.Check) string {
	b, err := os.ReadFile(filepath.Join(e.Workspace(ch), ck.Path))
	if err != nil {
		return "write your answer to " + ck.Path + " in the workspace"
	}
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			lines = append(lines, l)
		}
	}
	answer := strings.TrimSpace(strings.Join(lines, "\n"))
	if answer == "" {
		return ck.Path + " is empty"
	}
	if ref := ck.FromResource; ref != nil {
		m, err := e.K.Resolve(ref.Resource)
		if err != nil {
			return err.Error()
		}
		o, err := e.K.Get(ctx, m, challenge.NamespaceFor(ref.Namespace, ch), ref.ObjName)
		if err != nil {
			return "reference object is gone: " + err.Error()
		}
		vals, err := Extract(o.Object, ref.Path)
		if err != nil {
			return err.Error()
		}
		if !strings.EqualFold(joined(agg(vals)), answer) {
			return "that is not the right answer"
		}
	}
	for _, a := range ck.Assert {
		if a.Message == "" {
			a.Message = "that is not the right answer"
		}
		a.Path = ""
		if msg := EvaluateValues([]any{answer}, a); msg != "" {
			return msg
		}
	}
	return ""
}
