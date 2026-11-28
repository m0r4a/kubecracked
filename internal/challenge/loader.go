package challenge

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"

	"sigs.k8s.io/yaml"
)

const (
	// FileName is the file that defines a challenge, one per directory.
	FileName = "challenge.yaml"
	// IndexName is the catalog's category and resource order, at its root.
	IndexName = "categories.yaml"
)

// Index describes how categories and resources are ordered and named.
type Index struct {
	Categories []Category `json:"categories"`
}

// Category is one entry of categories.yaml.
type Category struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Resources []string `json:"resources"`
}

// Catalog is the full set of loaded challenges.
type Catalog struct {
	FS         fs.FS
	Index      Index
	Challenges []*Challenge
	byID       map[string]*Challenge
}

// Get returns the challenge with the given id.
func (c *Catalog) Get(id string) (*Challenge, bool) {
	ch, ok := c.byID[id]
	return ch, ok
}

// CategoryTitle returns the display name of a category, or its id if it
// isn't in categories.yaml.
func (c *Catalog) CategoryTitle(id string) string {
	for _, cat := range c.Index.Categories {
		if cat.ID == id {
			return cat.Title
		}
	}
	return id
}

// Load reads every challenge.yaml found under fsys. Strict decoding catches
// typos in field names, which matters when there are hundreds of files.
func Load(fsys fs.FS) (*Catalog, error) {
	cat := &Catalog{FS: fsys, byID: map[string]*Challenge{}}
	b, err := fs.ReadFile(fsys, IndexName)
	switch {
	case err == nil:
		if err := yaml.UnmarshalStrict(b, &cat.Index); err != nil {
			return nil, fmt.Errorf("%s: %w", IndexName, err)
		}
	case !errors.Is(err, fs.ErrNotExist): // an index is optional, an unreadable one isn't
		return nil, err
	}
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() != FileName {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		ch := &Challenge{}
		if err := yaml.UnmarshalStrict(b, ch); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		ch.Dir = path.Dir(p)
		if prev, dup := cat.byID[ch.ID]; dup {
			return fmt.Errorf("duplicate id %q in %s and %s", ch.ID, prev.Dir, ch.Dir)
		}
		cat.byID[ch.ID] = ch
		cat.Challenges = append(cat.Challenges, ch)
		return nil
	})
	if err != nil {
		return nil, err
	}
	cat.sort()
	return cat, nil
}

func (c *Catalog) sort() {
	catRank := map[string]int{}
	resRank := map[string]int{}
	for i, cat := range c.Index.Categories {
		catRank[cat.ID] = i
		for j, r := range cat.Resources {
			resRank[cat.ID+"/"+r] = j
		}
	}
	rank := func(m map[string]int, k string) int {
		if v, ok := m[k]; ok {
			return v
		}
		return 1 << 20
	}
	// By category, then resource (both in categories.yaml order, unknown ones
	// last and by name), then difficulty, then id.
	slices.SortStableFunc(c.Challenges, func(a, b *Challenge) int {
		return cmp.Or(
			cmp.Compare(rank(catRank, a.Category), rank(catRank, b.Category)),
			cmp.Compare(a.Category, b.Category),
			cmp.Compare(rank(resRank, a.Category+"/"+a.Resource), rank(resRank, b.Category+"/"+b.Resource)),
			cmp.Compare(a.Resource, b.Resource),
			cmp.Compare(a.Difficulty, b.Difficulty),
			cmp.Compare(a.ID, b.ID),
		)
	})
}

// Lint validates every challenge plus cross references.
func (c *Catalog) Lint() []error {
	var errs []error
	for _, ch := range c.Challenges {
		errs = append(errs, ch.Validate()...)
		for _, p := range ch.Prereqs {
			if _, ok := c.byID[p]; !ok {
				errs = append(errs, fmt.Errorf("%s: unknown prereq %q", ch.ID, p))
			}
		}
	}
	return errs
}

// ExtraFiles lists files shipped in the challenge's files/ directory, which
// are copied into the workspace on start (e.g. Helm charts).
func (c *Catalog) ExtraFiles(ch *Challenge) (fs.FS, bool) {
	sub, err := fs.Sub(c.FS, path.Join(ch.Dir, "files"))
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "."); err != nil {
		return nil, false
	}
	return sub, true
}
