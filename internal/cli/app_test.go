package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/m0r4a/kubecracked/internal/kube"
)

// TestNewAppKubeconfigPrecedence checks which kubeconfig and context kc uses
// for each mix of config file and --kubeconfig/--context flags.
func TestNewAppKubeconfigPrecedence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("KC_CONFIG", "")
	t.Setenv("KC_DB", "")
	t.Setenv("KC_CHALLENGES", "")
	t.Setenv("KC_WORKSPACE", "")
	writeConfig := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kindCfg := writeConfig("kind.yaml", "cluster: {mode: kind}\n")
	existingCfg := writeConfig("existing.yaml", "cluster: {mode: existing}\nkubeconfig: /home/x/homelab.yaml\ncontext: admin@homelab\n")
	kindKubeconfig := filepath.Join(dir, "data", "kubecracked", "kind-kubecracked.kubeconfig")
	flagKubeconfig, err := filepath.Abs("test.kubeconfig")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		o        options
		want     kube.Settings
		wantKind string
	}{
		{"kind mode", options{configPath: kindCfg}, kube.Settings{Kubeconfig: kindKubeconfig, Context: "kind-kubecracked"}, "kubecracked"},
		{"existing mode", options{configPath: existingCfg}, kube.Settings{Kubeconfig: "/home/x/homelab.yaml", Context: "admin@homelab"}, ""},
		{"--context keeps the config's kubeconfig", options{configPath: existingCfg, context: "other"}, kube.Settings{Kubeconfig: "/home/x/homelab.yaml", Context: "other"}, ""},
		{"--kubeconfig drops the config's context", options{configPath: existingCfg, kubeconfig: "test.kubeconfig"}, kube.Settings{Kubeconfig: flagKubeconfig}, ""},
		{"flags override kind mode", options{configPath: kindCfg, kubeconfig: "test.kubeconfig", context: "c"}, kube.Settings{Kubeconfig: flagKubeconfig, Context: "c"}, ""},
		{"--context alone overrides kind mode", options{configPath: kindCfg, context: "c"}, kube.Settings{Context: "c"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.o.dbPath = filepath.Join(t.TempDir(), "p.db")
			c.o.wsRoot = t.TempDir()
			a, err := newApp(c.o)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Store.Close()
			if a.KubeSettings != c.want || a.KindName != c.wantKind {
				t.Errorf("newApp() = %+v, kind %q; want %+v, kind %q", a.KubeSettings, a.KindName, c.want, c.wantKind)
			}
		})
	}
}
