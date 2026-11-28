package kube

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// Result of running an external command.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      error
}

// Output returns stdout and stderr combined and trimmed. When both are empty
// it returns the error, so a missing binary isn't reported as "".
func (r Result) Output() string {
	out := strings.TrimSpace(strings.TrimSpace(r.Stdout) + "\n" + strings.TrimSpace(r.Stderr))
	if out == "" && r.Err != nil {
		return r.Err.Error()
	}
	return out
}

// Run executes name with args, feeding stdin and extra env vars.
func Run(ctx context.Context, stdin string, env []string, dir string, name string, args ...string) Result {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.Env = append(os.Environ(), env...)
	// A missing dir (a challenge never started here, reset by kc gc) runs in
	// kc's directory: cleanup scripts must work without a workspace.
	if dir != "" {
		if _, err := os.Stat(dir); err == nil {
			cmd.Dir = dir
		}
	}
	err := cmd.Run()
	res := Result{Stdout: out.String(), Stderr: errb.String(), Err: err}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.ExitCode = ee.ExitCode()
	} else if err != nil {
		res.ExitCode = -1
	}
	return res
}

// Env is the environment that points kubectl/helm (also inside scripts) at
// the configured kubeconfig and context.
func (s Settings) Env() []string {
	var env []string
	if s.Kubeconfig != "" {
		env = append(env, "KUBECONFIG="+s.Kubeconfig)
	}
	if s.Context != "" {
		env = append(env, "KC_CONTEXT="+s.Context)
	}
	return env
}

func (s Settings) ctxArgs(flag string, args []string) []string {
	if s.Context == "" {
		return args
	}
	return append([]string{flag, s.Context}, args...)
}

// Kubectl runs kubectl against the configured cluster, feeding stdin.
func (s Settings) Kubectl(ctx context.Context, stdin string, args ...string) Result {
	return Run(ctx, stdin, s.Env(), "", "kubectl", s.ctxArgs("--context", args)...)
}

// Helm runs helm against the configured cluster.
func (s Settings) Helm(ctx context.Context, args ...string) Result {
	return Run(ctx, "", s.Env(), "", "helm", s.ctxArgs("--kube-context", args)...)
}

// Bash runs a script (see Bash) whose kubectl and helm talk to the
// configured cluster. env is added to the environment.
func (s Settings) Bash(ctx context.Context, script string, env []string, dir string) Result {
	return Bash(ctx, script, append(s.Env(), env...), dir)
}

const bashPrelude = `set -euo pipefail
if [ -n "${KC_CONTEXT:-}" ]; then
  kubectl() { command kubectl --context "$KC_CONTEXT" "$@"; }
  helm() { command helm --kube-context "$KC_CONTEXT" "$@"; }
fi
` + nodeHelpers

// nodeHelpers lets node challenges run commands as root on a node:
//
//	kc_node NODE 'systemctl stop containerd'
//
// On kind nodes (Docker containers) it uses docker exec, which works even
// when the API server is down. On other clusters, only reachable when the
// config sets nodeChallenges, it runs the command in the host's namespaces
// from a privileged Pod in kube-system.
const nodeHelpers = `
kc_node() {
  if [ -n "$(docker inspect -f '{{index .Config.Labels "io.x-k8s.kind.cluster"}}' "$1" 2>/dev/null)" ]; then
    # No -i, and stdin from /dev/null: a command on the node that reads stdin must
    # get EOF instead of waiting forever.
    docker exec "$1" sh -c "$2" < /dev/null
  else
    kc_node_pod "$1" "$2"
  fi
}

kc_node_pod() {
  local pod="kc-node-exec-$RANDOM$RANDOM" script status
  script=$(printf '%s' "$2" | base64 | tr -d '\n')
  kubectl run "$pod" -n kube-system --restart=Never --image=busybox:1.37 -q --overrides="{
    \"spec\": {\"nodeName\": \"$1\", \"hostPID\": true, \"tolerations\": [{\"operator\": \"Exists\"}],
      \"containers\": [{\"name\": \"exec\", \"image\": \"busybox:1.37\", \"securityContext\": {\"privileged\": true},
        \"env\": [{\"name\": \"SCRIPT\", \"value\": \"$script\"}],
        \"command\": [\"sh\", \"-c\", \"echo \$SCRIPT | base64 -d | nsenter -t 1 -m -u -i -n -p -- sh\"]}]}}" >/dev/null
  kubectl wait pod "$pod" -n kube-system --for=jsonpath='{.status.phase}'=Succeeded --timeout=120s >/dev/null 2>&1 || true
  status=$(kubectl get pod "$pod" -n kube-system -o jsonpath='{.status.phase}')
  kubectl logs "$pod" -n kube-system 2>/dev/null || true
  kubectl delete pod "$pod" -n kube-system --wait=false >/dev/null
  [ "$status" = Succeeded ]
}
`

// Bash runs a script with `set -euo pipefail` semantics and the kc_node
// helper. Its kubectl uses the environment as given: see Settings.Bash. The script is an
// argument, not stdin: with "bash -s", any command in it that reads stdin
// (docker exec -i, kubectl exec -i, read) would swallow the rest of the script.
func Bash(ctx context.Context, script string, env []string, dir string) Result {
	return Run(ctx, "", env, dir, "bash", "-c", bashPrelude+script)
}
