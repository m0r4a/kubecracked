package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestShellCommandPinsKubeconfigAfterUserRC(t *testing.T) {
	home := t.TempDir()
	kc := filepath.Join(home, "kind's.yaml")
	userCfg := `apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:6443"}}]
users: [{name: u, user: {token: s3cr3t}}]
contexts: [{name: kind-x, context: {cluster: c, user: u}}]
`
	if err := os.WriteFile(kc, []byte(userCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	sk := shellKube{kubeconfig: kc, context: "kind-x", namespace: "kc-pods-001"}

	tmp := t.TempDir()
	cmd, env, ctx, err := shellCommand("/usr/bin/zsh", tmp, sk)
	if err != nil {
		t.Fatal(err)
	}
	if ctx != "kind-x" {
		t.Errorf("context = %q", ctx)
	}
	want := "KUBECONFIG=" + filepath.Join(tmp, "context.yaml") + ":" + kc
	if !slices.Contains(env, want) || !slices.Contains(env, "ZDOTDIR="+tmp) {
		t.Errorf("zsh env = %v, want %q and ZDOTDIR", env, want)
	}
	if len(cmd.Args) != 1 {
		t.Errorf("zsh args = %v", cmd.Args)
	}
	override, _ := os.ReadFile(filepath.Join(tmp, "context.yaml"))
	for _, s := range []string{"current-context: kind-x", "namespace: kc-pods-001", "cluster: c", "user: u"} {
		if !strings.Contains(string(override), s) {
			t.Errorf("context.yaml lacks %q:\n%s", s, override)
		}
	}
	if strings.Contains(string(override), "s3cr3t") || strings.Contains(string(override), "server:") {
		t.Errorf("context.yaml copied credentials or clusters:\n%s", override)
	}
	rc, _ := os.ReadFile(filepath.Join(tmp, ".zshrc"))
	src, exp := strings.Index(string(rc), "/.zshrc\""), strings.Index(string(rc), "export KUBECONFIG=")
	if src < 0 || exp < src {
		t.Errorf(".zshrc must source the user's .zshrc before exporting KUBECONFIG:\n%s", rc)
	}
	if !strings.Contains(string(rc), `kind'\''s.yaml`) {
		t.Errorf(".zshrc doesn't quote the path:\n%s", rc)
	}

	// No context anywhere (missing file): nothing to pin, bash still wrapped.
	tmp = t.TempDir()
	cmd, _, ctx, err = shellCommand("/bin/bash", tmp, shellKube{kubeconfig: filepath.Join(home, "missing")})
	if err != nil {
		t.Fatal(err)
	}
	if ctx != "" || !slices.Contains(cmd.Args, "--rcfile") {
		t.Errorf("bash: context %q, args %v", ctx, cmd.Args)
	}
	if _, err := os.Stat(filepath.Join(tmp, "context.yaml")); err == nil {
		t.Error("no context: context.yaml should not be written")
	}
}

func TestTrackMouseMode(t *testing.T) {
	var tm term
	tm.trackMouseMode(ansi.ModeMouseNormal, true)
	tm.trackMouseMode(ansi.ModeMouseAnyEvent, true)
	tm.trackMouseMode(ansi.ModeBracketedPaste, true) // not a mouse mode
	tm.trackMouseMode(ansi.ModeMouseNormal, false)
	if tm.mouse.Load() == 0 {
		t.Fatal("any-event mode is still on")
	}
	tm.trackMouseMode(ansi.ModeMouseAnyEvent, false)
	if got := tm.mouse.Load(); got != 0 {
		t.Fatalf("all mouse modes off, got bits %b", got)
	}
}
