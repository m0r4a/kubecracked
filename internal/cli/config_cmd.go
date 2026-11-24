package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/m0r4a/kubecracked/internal/config"
	"github.com/m0r4a/kubecracked/internal/theme"
)

func configCmd(app **App, o *options) *cobra.Command {
	cfgPath := func() string { return first(o.configPath, config.Path()) }
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Manage the config file",
		Args:  cobra.NoArgs,
		// Config commands must work even when the config file is broken (so
		// `set`/`edit` can fix it), so they skip the full app setup.
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(cfgPath())
			*app = &App{Config: cfg}
			if err != nil && cmd.Name() == "show" {
				return fmt.Errorf("config %s: %w", cfgPath(), err)
			}
			return nil
		},
		RunE: func(*cobra.Command, []string) error {
			return fmt.Errorf("kc config needs a subcommand: init, path, show, edit or set (e.g. kc config set cluster.mode existing)\n" +
				"  note: --kubeconfig/--context are global flags for a single run, they don't change the config file")
		},
	}
	var force bool
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Write a commented config file with the defaults",
		RunE: func(*cobra.Command, []string) error {
			p := cfgPath()
			if _, err := os.Stat(p); err == nil && !force {
				return fmt.Errorf("%s already exists (use --force to overwrite)", p)
			}
			if err := writeTemplate(p); err != nil {
				return err
			}
			lipgloss.Println(theme.Ok.Render(theme.IconPass+" wrote ") + p)
			return nil
		},
	}
	initCmd.Flags().BoolVar(&force, "force", false, "overwrite an existing file")
	path := &cobra.Command{
		Use:   "path",
		Short: "Print the config file path",
		Run:   func(*cobra.Command, []string) { fmt.Println(cfgPath()) },
	}
	show := &cobra.Command{
		Use:   "show",
		Short: "Print the effective config",
		RunE: func(*cobra.Command, []string) error {
			b, err := yaml.Marshal((*app).Config)
			if err != nil {
				return err
			}
			lipgloss.Println(theme.Dim.Render("# " + cfgPath()))
			fmt.Print(string(b))
			return nil
		},
	}
	edit := &cobra.Command{
		Use:   "edit",
		Short: "Open the config file in your editor",
		RunE: func(*cobra.Command, []string) error {
			p := cfgPath()
			if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
				if err := writeTemplate(p); err != nil {
					return err
				}
			}
			args := append((*app).Config.EditorCmd(), p)
			c := exec.Command(args[0], args[1:]...)
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			return c.Run()
		},
	}
	set := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Change one setting in the config file (comments are kept)",
		Long: "Change one setting in the config file, creating it from the template if needed.\n" +
			"Lists take comma-separated values (\"\" for an empty list); booleans take true/false.\n\n" +
			"Keys:\n  " + strings.Join(config.KeyNames(), "\n  ") + "\n\n" +
			"Examples:\n" +
			"  kc config set cluster.mode existing\n" +
			"  kc config set kubeconfig ~/.kube/homelab.yaml\n" +
			"  kc config set context kubernetes-admin@homelab\n" +
			"  kc config set filters.maxDifficulty 4\n" +
			"  kc config set filters.excludeTypes helm,cleanup",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) != 2 {
				return fmt.Errorf("usage: kc config set <key> <value> (kc config set --help lists the keys)")
			}
			return nil
		},
		RunE: func(_ *cobra.Command, args []string) error {
			p := cfgPath()
			if err := config.Set(p, args[0], args[1]); err != nil {
				return err
			}
			lipgloss.Println(theme.Ok.Render(theme.IconPass+" ") + args[0] + " = " + strconv.Quote(args[1]) + theme.Dim.Render("  ("+p+")"))
			return nil
		},
	}
	cmd.AddCommand(initCmd, path, show, edit, set)
	return cmd
}

// writeTemplate writes the commented default config to p.
func writeTemplate(p string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(config.Template), 0o644)
}
