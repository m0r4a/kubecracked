package kube

import (
	"context"
	"strings"
	"testing"
)

// TestBashRunsEveryLine guards against scripts on stdin: a command that reads
// stdin must not swallow the lines after it.
func TestBashRunsEveryLine(t *testing.T) {
	r := Bash(context.Background(), "cat > /dev/null\necho second line ran\n", nil, "")
	if r.ExitCode != 0 || !strings.Contains(r.Stdout, "second line ran") {
		t.Errorf("Bash() = exit %d, stdout %q, stderr %q; want the second line to run", r.ExitCode, r.Stdout, r.Stderr)
	}
}
