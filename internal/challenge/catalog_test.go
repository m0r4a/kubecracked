package challenge_test

import (
	"io/fs"
	"os"
	"testing"

	"github.com/m0r4a/kubecracked/challenges"
	"github.com/m0r4a/kubecracked/internal/challenge"
)

// TestEmbeddedCatalog loads the catalog built into kc and lints it, so a
// broken challenge fails `go test` without a cluster.
func TestEmbeddedCatalog(t *testing.T) {
	cat, err := challenge.Load(challenges.FS)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range cat.Lint() {
		t.Error(err)
	}
}

// TestEveryCategoryIsEmbedded catches a category directory that is missing
// from the //go:embed list in challenges/embed.go.
func TestEveryCategoryIsEmbedded(t *testing.T) {
	onDisk, err := os.ReadDir("../../challenges")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range onDisk {
		if !e.IsDir() {
			continue
		}
		if _, err := fs.Stat(challenges.FS, e.Name()); err != nil {
			t.Errorf("category %s is not embedded: add all:%s to challenges/embed.go", e.Name(), e.Name())
		}
	}
}
