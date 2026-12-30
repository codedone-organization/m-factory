// Package config edits configuration files for BDD scenarios.
package config

import (
	"go.yaml.in/yaml/v3"
	"os"
	"testing"
)

// EditYAML changes a YAML file through its node tree, which keeps the rest of
// the file and its comments.
func EditYAML(t *testing.T, path string, change func(document *yaml.Node)) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(raw, &document); err != nil || len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
		t.Fatalf("parse %s: %v", path, err)
	}
	change(&document)
	updated, err := yaml.Marshal(&document)
	if err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := os.WriteFile(path, updated, 0o600); err != nil {
		t.Fatal(err)
	}
}

// mapping is the mapping under key in node (a document or a mapping), added
// when it is missing.
func Mapping(node *yaml.Node, key string) *yaml.Node {
	if node.Kind == yaml.DocumentNode {
		node = node.Content[0]
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key && node.Content[index+1].Kind == yaml.MappingNode {
			return node.Content[index+1]
		}
	}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, child)
	return child
}

// SetScalar sets key in a mapping to value, which YAML reads by its own rules
// (true is a boolean, 127.0.0.1:0 a string).
func SetScalar(node *yaml.Node, key, value string) {
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			node.Content[index+1] = &yaml.Node{Kind: yaml.ScalarNode, Value: value}
			return
		}
	}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &yaml.Node{Kind: yaml.ScalarNode, Value: value})
}
