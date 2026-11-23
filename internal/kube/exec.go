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
	cmd.Env = append(append(os.Environ(), ToolEnv()...), env...)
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

// ToolEnv is the environment that points kubectl/helm (also inside scripts)
// at the configured kubeconfig and context.
func ToolEnv() []string {
	var env []string
	if Kubeconfig != "" {
		env = append(env, "KUBECONFIG="+Kubeconfig)
	}
	if Context != "" {
		env = append(env, "KC_CONTEXT="+Context)
	}
	return env
}

func ctxArgs(flag string, args []string) []string {
	if Context == "" {
		return args
	}
	return append([]string{flag, Context}, args...)
}

// Kubectl runs kubectl against the configured context, feeding stdin.
func Kubectl(ctx context.Context, stdin string, args ...string) Result {
	return Run(ctx, stdin, nil, "", "kubectl", ctxArgs("--context", args)...)
}

// Helm runs helm against the configured context.
func Helm(ctx context.Context, args ...string) Result {
	return Run(ctx, "", nil, "", "helm", ctxArgs("--kube-context", args)...)
}

const bashPrelude = `set -euo pipefail
if [ -n "${KC_CONTEXT:-}" ]; then
  kubectl() { command kubectl --context "$KC_CONTEXT" "$@"; }
  helm() { command helm --kube-context "$KC_CONTEXT" "$@"; }
fi
`

// Bash runs a script with `set -euo pipefail` semantics.
func Bash(ctx context.Context, script string, env []string, dir string) Result {
	return Run(ctx, bashPrelude+script, env, dir, "bash", "-s")
}
