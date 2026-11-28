package challenge

import (
	"strings"
	"testing"
)

func TestDocsVisible(t *testing.T) {
	cases := []struct {
		typ        string
		hints      int
		done, want bool
	}{
		{TypeBuild, 0, false, true},
		{TypeTroubleshoot, 0, false, false},
		{TypeTroubleshoot, 1, false, true},
		{TypeFix, 0, true, true},
	}
	for _, c := range cases {
		ch := &Challenge{Type: c.typ}
		if got := ch.DocsVisible(c.hints, c.done); got != c.want {
			t.Errorf("%s, %d hints, done %v: DocsVisible() = %v; want %v", c.typ, c.hints, c.done, got, c.want)
		}
	}
}

func TestValidateDocs(t *testing.T) {
	ch := &Challenge{Docs: []Doc{
		{Title: "ok", URL: "https://kubernetes.io/docs/concepts/workloads/pods/"},
		{Title: "http", URL: "http://kubernetes.io/docs/"},
		{Title: "elsewhere", URL: "https://example.com/pods"},
		{Title: "no url"},
	}}
	var docErrs []string
	for _, err := range ch.Validate() {
		if strings.Contains(err.Error(), "doc ") {
			docErrs = append(docErrs, err.Error())
		}
	}
	if len(docErrs) != 3 {
		t.Errorf("Validate() doc errors = %q; want 3 (http, elsewhere, no url)", docErrs)
	}
}

func TestValidateFiles(t *testing.T) {
	ch := &Challenge{Files: map[string]string{
		"solution.yaml":     "",
		"chart/values.yaml": "",
		"../.bashrc":        "",
		"/etc/passwd":       "",
	}}
	var fileErrs []string
	for _, err := range ch.Validate() {
		if strings.Contains(err.Error(), "file ") {
			fileErrs = append(fileErrs, err.Error())
		}
	}
	if len(fileErrs) != 2 {
		t.Errorf("Validate() file errors = %q; want 2 (../.bashrc, /etc/passwd)", fileErrs)
	}
}

func TestCheckProblems(t *testing.T) {
	cases := []struct {
		ck   Check
		want int
	}{
		{Check{Resource: "pods"}, 0},
		{Check{}, 1}, // resource is the default type
		{Check{Type: CheckScript, Run: "true", Timeout: "30s"}, 0},
		{Check{Type: CheckScript, Timeout: "soon"}, 2},
		{Check{Type: CheckCanI, As: "x", Verb: "get"}, 1},
		{Check{Type: "magic"}, 1},
		{Check{Resource: "pods", Assert: []Assertion{{Path: ".x", Equals: "a"}}}, 0},
		{Check{Resource: "pods", Assert: []Assertion{{Path: ".x", Gte: ptr(1.0), Lt: ptr(3.0)}}}, 0}, // a range is one operator
		{Check{Resource: "pods", Assert: []Assertion{{Path: ".x", Exists: ptr(true), Equals: "a"}}}, 1},
		{Check{Resource: "pods", Assert: []Assertion{{Path: ".x"}}}, 0}, // no operator: the path must exist
		{Check{Resource: "pods", Count: &Assertion{Len: ptr(2)}}, 1},
		{Check{Type: CheckExec, Pod: "p", Command: []string{"true"}, Output: &Assertion{Contains: "a", Matches: "b"}}, 1},
	}
	for _, c := range cases {
		if got := c.ck.problems(); len(got) != c.want {
			t.Errorf("%+v: problems() = %q; want %d", c.ck, got, c.want)
		}
	}
}

func TestQuoteInNodeComment(t *testing.T) {
	ok := "kc_node \"$cp\" '\n  # restart it, then wait\n  systemctl restart kubelet'\necho done # it's fine out here\n"
	bad := "kc_node \"$cp\" '\n  # the restore didn't fill it\n  rm -rf /x'\n"
	if got := quoteInNodeComment(ok); got != "" {
		t.Errorf("quoteInNodeComment(ok) = %q; want none", got)
	}
	if got := quoteInNodeComment(bad); got != "# the restore didn't fill it" {
		t.Errorf("quoteInNodeComment(bad) = %q", got)
	}
}

func TestGrepQAfterLogs(t *testing.T) {
	ok := "kubectl logs web | grep ready > /dev/null || exit 1\nkubectl get pods | grep -q web\n"
	bad := "x=1\n  kubectl logs deploy/web -c app 2>/dev/null | grep -qx ready || exit 1\n"
	if got := grepQAfterLogs(ok); got != "" {
		t.Errorf("grepQAfterLogs(ok) = %q; want none", got)
	}
	if got := grepQAfterLogs(bad); got != "kubectl logs deploy/web -c app 2>/dev/null | grep -qx ready || exit 1" {
		t.Errorf("grepQAfterLogs(bad) = %q", got)
	}
}

func ptr[T any](v T) *T { return &v }
