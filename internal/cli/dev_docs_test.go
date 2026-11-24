package cli

import "testing"

func TestHasAnchor(t *testing.T) {
	body := `<h2 id=quota-for-storage>Storage</h2><h3 id="stable-network-id">x</h3><a href="#ghost">`
	for anchor, want := range map[string]bool{
		"quota-for-storage": true,
		"stable-network-id": true,
		"quota-for":         false,
		"ghost":             false,
	} {
		if got := hasAnchor(body, anchor); got != want {
			t.Errorf("hasAnchor(%q) = %v, want %v", anchor, got, want)
		}
	}
}
