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
