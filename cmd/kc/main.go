// Command kc is the kubecracked CLI and TUI.
package main

import (
	"fmt"
	"os"

	"github.com/m0r4a/kubecracked/internal/cli"
	"github.com/m0r4a/kubecracked/internal/theme"
)

func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, theme.Bad.Render(theme.IconFail+" ")+err.Error())
		os.Exit(1)
	}
}
