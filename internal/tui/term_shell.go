package tui

// The embedded shell must talk to the same cluster as kc, with the
// challenge's namespace as the default. Passing KUBECONFIG
// in the environment isn't enough: the user's shell startup files run after
// it and may export their own (e.g. a homelab kubeconfig). So the shell starts
// through a small rc file that loads the user's files first and then sets
// KUBECONFIG back.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/m0r4a/kubecracked/internal/kube"
)

// shellKube is what the embedded shell's kubectl/helm must use.
type shellKube struct {
	kubeconfig string // file(s) kc loaded, never empty
	context    string // context kc talks to; "" keeps the file's current-context
	namespace  string // default namespace for kubectl/helm ("" = the context's own)
}

// currentShellKube resolves the kubeconfig and context kc itself uses.
func currentShellKube(ks kube.Settings, resolvedContext, namespace string) shellKube {
	sk := shellKube{kubeconfig: ks.Kubeconfig, context: ks.Context, namespace: namespace}
	if sk.kubeconfig == "" {
		sk.kubeconfig = os.Getenv("KUBECONFIG")
	}
	if sk.kubeconfig == "" {
		home, _ := os.UserHomeDir()
		sk.kubeconfig = filepath.Join(home, ".kube", "config")
	}
	if sk.context == "" {
		sk.context = resolvedContext
	}
	return sk
}

// shellCommand builds the shell command and the env vars it needs. Files go
// into tmp, which the caller removes when the shell exits. It also returns
// the context the shell's kubectl ends up using.
func shellCommand(shell, tmp string, sk shellKube) (*exec.Cmd, []string, string, error) {
	kubeconfig := sk.kubeconfig
	// Pin the context and the challenge namespace with a small kubeconfig
	// listed first (see kube.WriteContextOverride: no credentials copied).
	ctxFile := filepath.Join(tmp, "context.yaml")
	ctx, err := kube.WriteContextOverride(ctxFile, sk.kubeconfig, sk.context, sk.namespace)
	if err != nil {
		return nil, nil, "", err
	}
	if ctx != "" {
		kubeconfig = ctxFile + string(os.PathListSeparator) + kubeconfig
	}
	env := []string{"KUBECONFIG=" + kubeconfig}
	export := "export KUBECONFIG=" + shellQuote(kubeconfig) + "\n"

	switch filepath.Base(shell) {
	case "zsh":
		// zsh reads $ZDOTDIR/.zshenv and then $ZDOTDIR/.zshrc: point ZDOTDIR at
		// tmp, source the user's files from there and restore ZDOTDIR first.
		orig, had := os.LookupEnv("ZDOTDIR")
		restore := "unset ZDOTDIR\n"
		if had {
			restore = "ZDOTDIR=" + shellQuote(orig) + "\n"
		}
		zshenv := restore +
			`[ -f "${ZDOTDIR:-$HOME}/.zshenv" ] && source "${ZDOTDIR:-$HOME}/.zshenv"` + "\n" +
			"ZDOTDIR=" + shellQuote(tmp) + "\n"
		zshrc := restore +
			`[ -f "${ZDOTDIR:-$HOME}/.zshrc" ] && source "${ZDOTDIR:-$HOME}/.zshrc"` + "\n" + export
		if err := os.WriteFile(filepath.Join(tmp, ".zshenv"), []byte(zshenv), 0o600); err != nil {
			return nil, nil, "", err
		}
		if err := os.WriteFile(filepath.Join(tmp, ".zshrc"), []byte(zshrc), 0o600); err != nil {
			return nil, nil, "", err
		}
		return exec.Command(shell), append(env, "ZDOTDIR="+tmp), ctx, nil
	case "bash":
		rc := filepath.Join(tmp, "bashrc")
		if err := os.WriteFile(rc, []byte(`[ -f ~/.bashrc ] && . ~/.bashrc`+"\n"+export), 0o600); err != nil {
			return nil, nil, "", err
		}
		return exec.Command(shell, "--rcfile", rc, "-i"), env, ctx, nil
	case "fish":
		return exec.Command(shell, "-C", "set -gx KUBECONFIG "+shellQuote(kubeconfig)), env, ctx, nil
	}
	return exec.Command(shell), env, ctx, nil // other shells: the env var, and hope rc files leave it alone
}

// shellQuote wraps s in single quotes for sh/zsh/bash (and fish, for paths
// without single quotes).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
