package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")

	// Creates the file from the template on first use.
	if err := Set(path, "cluster.mode", "existing"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.KindMode() {
		t.Fatalf("mode not applied: %+v", cfg.Cluster)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "# Where challenges run.") {
		t.Fatal("template comments were lost")
	}

	cases := []struct {
		key, value string
		check      func(Config) bool
	}{
		{"filters.maxDifficulty", "4", func(c Config) bool { return c.Filters.MaxDifficulty == 4 }},
		{"filters.excludeTypes", "helm, cleanup", func(c Config) bool {
			return strings.Join(c.Filters.ExcludeTypes, ",") == "helm,cleanup"
		}},
		{"filters.types", "", func(c Config) bool { return len(c.Filters.Types) == 0 }},
		{"locks", "false", func(c Config) bool { return !c.LocksEnabled() }},
		{"editor", "nvim", func(c Config) bool { return c.Editor == "nvim" }},
		{"cluster.nodeImage", "kindest/node:v1.34.0", func(c Config) bool { return c.Cluster.NodeImage == "kindest/node:v1.34.0" }},
		{"context", "", func(c Config) bool { return c.Context == "" }},
	}
	for _, c := range cases {
		if err := Set(path, c.key, c.value); err != nil {
			t.Fatalf("%s: %v", c.key, err)
		}
		cfg, err := Load(path)
		if err != nil || !c.check(cfg) {
			t.Fatalf("%s=%q not applied (err %v): %+v", c.key, c.value, err, cfg)
		}
	}
}

func TestSetRejects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Set(path, "cluster.mode", "kind"); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for _, c := range [][2]string{
		{"nope", "1"},
		{"locks", "maybe"},
		{"filters.maxDifficulty", "x"},
		{"cluster.mode", "banana"},
	} {
		if err := Set(path, c[0], c[1]); err == nil {
			t.Fatalf("%s=%s should fail", c[0], c[1])
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("a rejected value modified the file")
	}
}
