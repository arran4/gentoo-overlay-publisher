package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// TypedEntry is an in-memory overlay entry with explicit field presence.
// Go zero values normally mean omitted. List the YAML path of a field in Set
// to supply its value even when it is false, zero or empty, for example
// "meta_cache", "keep_versions" or "repository.pull_request.base.branch".
// List a path in Clear to clear an inherited value, like YAML null.
type TypedEntry struct {
	Overlay GentooOverlay
	Set     []string
	Clear   []string
}

// FromTypedEntries creates a preference layer from typed entries with
// presence-aware overrides. Unknown paths and paths in both lists are errors.
// Entries behave like those from FromTyped for every field not named.
func FromTypedEntries(label string, entries ...TypedEntry) (Layer, error) {
	result := Layer{label: label}
	for i, entry := range entries {
		node := new(yaml.Node)
		if err := node.Encode(entry.Overlay); err != nil {
			return Layer{}, fmt.Errorf("%s: encode gentoo_overlays[%d]", label, i)
		}
		preserveEmptyLists(node, entry.Overlay)
		if err := applyPresence(node, entry); err != nil {
			return Layer{}, fmt.Errorf("%s: gentoo_overlays[%d]: %w", label, i, err)
		}
		if err := validateEntry(label, i, node); err != nil {
			return Layer{}, err
		}
		result.entries = append(result.entries, node)
	}
	return result, nil
}

func applyPresence(node *yaml.Node, entry TypedEntry) error {
	for _, name := range entry.Set {
		if slices.Contains(entry.Clear, name) {
			return fmt.Errorf("%s is both set and cleared", name)
		}
		keys := strings.Split(name, ".")
		value, ok := typedField(reflect.ValueOf(entry.Overlay), keys)
		if !ok {
			return fmt.Errorf("unknown preference %q", name)
		}
		encoded := new(yaml.Node)
		if err := encoded.Encode(value.Interface()); err != nil {
			return fmt.Errorf("encode %s", name)
		}
		if value.Kind() == reflect.Slice && value.IsNil() {
			encoded = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		}
		replaceField(node, keys, encoded)
	}
	for _, name := range entry.Clear {
		keys := strings.Split(name, ".")
		if _, ok := typedField(reflect.ValueOf(entry.Overlay), keys); !ok {
			return fmt.Errorf("unknown preference %q", name)
		}
		replaceField(node, keys, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"})
	}
	return nil
}

// typedField finds a value by YAML path, following inline embedded structs.
func typedField(v reflect.Value, keys []string) (reflect.Value, bool) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v = reflect.Zero(v.Type().Elem())
		} else {
			v = v.Elem()
		}
	}
	if v.Kind() != reflect.Struct || len(keys) == 0 {
		return reflect.Value{}, false
	}
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		name, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		switch {
		case strings.Contains(options, "inline"):
			if found, ok := typedField(v.Field(i), keys); ok {
				return found, true
			}
		case name == keys[0]:
			if len(keys) == 1 {
				return v.Field(i), true
			}
			return typedField(v.Field(i), keys[1:])
		}
	}
	return reflect.Value{}, false
}

func replaceField(node *yaml.Node, keys []string, value *yaml.Node) {
	for _, key := range keys[:len(keys)-1] {
		child := field(node, key)
		if child == nil || child.Kind != yaml.MappingNode {
			child = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setKey(node, key, child)
		}
		node = child
	}
	setKey(node, keys[len(keys)-1], value)
}

func setKey(node *yaml.Node, name string, value *yaml.Node) {
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == name {
			node.Content[i+1] = value
			return
		}
	}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, value)
}
