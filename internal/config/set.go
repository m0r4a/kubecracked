package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
)

type keyKind int

const (
	kindString keyKind = iota
	kindInt
	kindBool
	kindList
)

// Keys lists every setting `kc config set` accepts, with its value type.
var Keys = map[string]keyKind{
	"cluster.mode":              kindString,
	"cluster.name":              kindString,
	"cluster.workers":           kindInt,
	"cluster.nodeImage":         kindString,
	"cluster.ciliumVersion":     kindString,
	"kubeconfig":                kindString,
	"context":                   kindString,
	"workspace":                 kindString,
	"database":                  kindString,
	"challengesDir":             kindString,
	"editor":                    kindString,
	"locks":                     kindBool,
	"nodeChallenges":            kindBool,
	"filters.minDifficulty":     kindInt,
	"filters.maxDifficulty":     kindInt,
	"filters.types":             kindList,
	"filters.excludeTypes":      kindList,
	"filters.categories":        kindList,
	"filters.excludeCategories": kindList,
	"filters.hideCompleted":     kindBool,
	"filters.hideUnavailable":   kindBool,
}

// KeyNames returns the settable keys, sorted.
func KeyNames() []string {
	names := make([]string, 0, len(Keys))
	for k := range Keys {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

// Set changes one key in the config file at path, creating the file from
// Template if needed. It edits the YAML node tree so comments survive, and
// validates the result with Load's rules before writing.
func Set(path, key, value string) error {
	kind, ok := Keys[key]
	if !ok {
		return fmt.Errorf("unknown key %q; valid keys: %s", key, strings.Join(KeyNames(), ", "))
	}
	val, err := valueNode(kind, value)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}

	src, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		src = []byte(Template)
	} else if err != nil {
		return err
	}
	var doc yamlv3.Node
	if err := yamlv3.Unmarshal(src, &doc); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	if doc.Kind == 0 {
		doc = yamlv3.Node{Kind: yamlv3.DocumentNode, Content: []*yamlv3.Node{{Kind: yamlv3.MappingNode}}}
	}
	if doc.Kind != yamlv3.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yamlv3.MappingNode {
		return fmt.Errorf("%s is not a YAML mapping", path)
	}
	setPath(doc.Content[0], strings.Split(key, "."), val)

	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	out := spaceSections(buf.Bytes())

	// Validate exactly like Load does before touching the file.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	if _, err := Load(tmp.Name()); err != nil {
		return fmt.Errorf("invalid value: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}

func valueNode(kind keyKind, value string) (*yamlv3.Node, error) {
	scalar := func(tag, v string) *yamlv3.Node {
		return &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: tag, Value: v}
	}
	switch kind {
	case kindInt:
		if _, err := strconv.Atoi(value); err != nil {
			return nil, fmt.Errorf("expected an integer, got %q", value)
		}
		return scalar("!!int", value), nil
	case kindBool:
		b, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("expected true or false, got %q", value)
		}
		return scalar("!!bool", strconv.FormatBool(b)), nil
	case kindList:
		seq := &yamlv3.Node{Kind: yamlv3.SequenceNode, Style: yamlv3.FlowStyle}
		for _, item := range strings.Split(value, ",") {
			if item = strings.TrimSpace(item); item != "" {
				seq.Content = append(seq.Content, scalar("!!str", item))
			}
		}
		return seq, nil
	}
	n := scalar("!!str", value)
	if value == "" {
		n.Style = yamlv3.DoubleQuotedStyle
	}
	return n, nil
}

// setPath walks/creates nested mappings and replaces the leaf value.
func setPath(m *yamlv3.Node, path []string, val *yamlv3.Node) {
	for i := 0; i < len(m.Content)-1; i += 2 {
		if m.Content[i].Value != path[0] {
			continue
		}
		if len(path) == 1 {
			// Keep any line comment that sat next to the old value.
			val.LineComment = m.Content[i+1].LineComment
			m.Content[i+1] = val
			return
		}
		child := m.Content[i+1]
		if child.Kind != yamlv3.MappingNode {
			child = &yamlv3.Node{Kind: yamlv3.MappingNode}
			m.Content[i+1] = child
		}
		setPath(child, path[1:], val)
		return
	}
	key := &yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: "!!str", Value: path[0]}
	if len(path) == 1 {
		m.Content = append(m.Content, key, val)
		return
	}
	child := &yamlv3.Node{Kind: yamlv3.MappingNode}
	m.Content = append(m.Content, key, child)
	setPath(child, path[1:], val)
}

// spaceSections tidies yaml.v3 output, which drops some blank lines and
// doubles others: runs of blank lines collapse to one, and a top-level
// comment block that follows a value gets a blank line before it.
func spaceSections(b []byte) []byte {
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	var out []string
	for _, l := range lines {
		prev := ""
		if len(out) > 0 {
			prev = out[len(out)-1]
		}
		if l == "" && (len(out) == 0 || prev == "") {
			continue
		}
		if strings.HasPrefix(l, "#") && prev != "" && !strings.HasPrefix(prev, "#") {
			out = append(out, "")
		}
		out = append(out, l)
	}
	return []byte(strings.Join(out, "\n") + "\n")
}
