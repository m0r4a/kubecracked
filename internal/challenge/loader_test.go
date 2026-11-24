package challenge

import (
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func challengeYAML(id, category, resource string, difficulty int) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("id: " + id + "\ntitle: t\ncategory: " + category + "\nresource: " + resource +
		"\ntype: build\ndifficulty: " + strconv.Itoa(difficulty) + "\ndescription: d\n")}
}

func TestLoadSortsByIndex(t *testing.T) {
	fsys := fstest.MapFS{
		IndexName: {Data: []byte(`categories:
  - {id: workloads, title: Workloads, resources: [pods, deployments]}
  - {id: networking, title: Networking, resources: [services]}
`)},
		"networking/services/001/challenge.yaml":   challengeYAML("svc-001", "networking", "services", 1),
		"workloads/deployments/001/challenge.yaml": challengeYAML("deploy-001", "workloads", "deployments", 1),
		"workloads/pods/002/challenge.yaml":        challengeYAML("pods-002", "workloads", "pods", 3),
		"workloads/pods/001/challenge.yaml":        challengeYAML("pods-001", "workloads", "pods", 1),
		"zzz/things/001/challenge.yaml":            challengeYAML("thing-001", "zzz", "things", 1),
		"aaa/things/001/challenge.yaml":            challengeYAML("aaa-001", "aaa", "things", 1),
	}
	cat, err := Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, ch := range cat.Challenges {
		ids = append(ids, ch.ID)
	}
	// Index order first (categories, then resources, then difficulty), then
	// unknown categories alphabetically.
	want := "pods-001 pods-002 deploy-001 svc-001 aaa-001 thing-001"
	if got := strings.Join(ids, " "); got != want {
		t.Errorf("order = %s; want %s", got, want)
	}
	if ch, ok := cat.Get("pods-002"); !ok || ch.Dir != "workloads/pods/002" {
		t.Errorf("Get(pods-002) = %v, %v", ch, ok)
	}
	if got := cat.CategoryTitle("networking"); got != "Networking" {
		t.Errorf("CategoryTitle(networking) = %q", got)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"duplicate id": {
			"a/x/1/challenge.yaml": challengeYAML("dup-001", "a", "x", 1),
			"a/x/2/challenge.yaml": challengeYAML("dup-001", "a", "x", 2),
		},
		"unknown field": {
			"a/x/1/challenge.yaml": {Data: []byte("id: x-001\ntitel: typo\n")},
		},
	}
	for name, fsys := range cases {
		if _, err := Load(fsys); err == nil {
			t.Errorf("%s: Load() should fail", name)
		}
	}
}
