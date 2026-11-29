package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"

	"gopkg.in/yaml.v3"
)

// Layer holds preferences and the presence of each supplied field. A decoded
// zero value alone cannot distinguish explicit false or null from omission.
type Layer struct {
	label   string
	entries []*yaml.Node
}

// Parse reads the version 1 standalone document.
func Parse(label string, data []byte) (Layer, error) {
	return parseLayer(label, data, true)
}

// ParseGoReleaserStanza reads only gentoo_overlays from a GoReleaser document.
func ParseGoReleaserStanza(label string, data []byte) (Layer, error) {
	return parseLayer(label, data, false)
}

// FromTyped creates a preference layer from an in-memory document. Empty lists
// are preserved. Scalar zero values with omitempty are omitted.
func FromTyped(label string, overlays ...GentooOverlay) (Layer, error) {
	result := Layer{label: label}
	for i, entry := range overlays {
		node := new(yaml.Node)
		if err := node.Encode(entry); err != nil {
			return Layer{}, fmt.Errorf("%s: encode gentoo_overlays[%d]", label, i)
		}
		preserveEmptyLists(node, entry)
		if err := validateEntry(label, i, node); err != nil {
			return Layer{}, err
		}
		result.entries = append(result.entries, node)
	}
	return result, nil
}

func preserveEmptyLists(node *yaml.Node, entry GentooOverlay) {
	for _, list := range []struct {
		name  string
		empty bool
	}{
		{"ids", entry.IDs != nil && len(entry.IDs) == 0},
		{"keywords", entry.Keywords != nil && len(entry.Keywords) == 0},
		{"maintainers", entry.Maintainers != nil && len(entry.Maintainers) == 0},
		{"useflags", entry.UseFlags != nil && len(entry.UseFlags) == 0},
		{"files", entry.Files != nil && len(entry.Files) == 0},
		{"dobin", entry.Dobin != nil && len(entry.Dobin) == 0},
		{"doconfd", entry.Doconfd != nil && len(entry.Doconfd) == 0},
		{"dodir", entry.Dodir != nil && len(entry.Dodir) == 0},
		{"dodoc", entry.Dodoc != nil && len(entry.Dodoc) == 0},
		{"doenvd", entry.Doenvd != nil && len(entry.Doenvd) == 0},
		{"doexe", entry.Doexe != nil && len(entry.Doexe) == 0},
		{"doheader", entry.Doheader != nil && len(entry.Doheader) == 0},
		{"doinitd", entry.Doinitd != nil && len(entry.Doinitd) == 0},
		{"doins", entry.Doins != nil && len(entry.Doins) == 0},
		{"doman", entry.Doman != nil && len(entry.Doman) == 0},
		{"dosbin", entry.Dosbin != nil && len(entry.Dosbin) == 0},
		{"dosym", entry.Dosym != nil && len(entry.Dosym) == 0},
		{"systemd", entry.Systemd != nil && len(entry.Systemd) == 0},
		{"eclasses", entry.Eclasses != nil && len(entry.Eclasses) == 0},
		{"manifest_hashes", entry.ManifestHashes != nil && len(entry.ManifestHashes) == 0},
	} {
		if list.empty {
			node.Content = append(node.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: list.name},
				&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"})
		}
	}
	if entry.Upstream.RemoteIDs != nil && len(entry.Upstream.RemoteIDs) == 0 {
		upstream := field(node, "upstream")
		if upstream == nil {
			upstream = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "upstream"}, upstream)
		}
		upstream.Content = append(upstream.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "remote_ids"},
			&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"})
	}
}

// Document returns the portable typed preferences without applying defaults.
func (l Layer) Document() Document {
	out := Document{Version: 1}
	for _, node := range l.entries {
		out.Overlays = append(out.Overlays, decodeEntry(node))
	}
	return out
}

func parseLayer(label string, data []byte, standalone bool) (Layer, error) {
	result := Layer{label: label}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	err := decoder.Decode(&root)
	if errors.Is(err, io.EOF) && !standalone {
		return result, nil
	}
	if err != nil || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return Layer{}, fmt.Errorf("%s: expected a YAML mapping", label)
	}
	var trailing yaml.Node
	if !errors.Is(decoder.Decode(&trailing), io.EOF) {
		return Layer{}, fmt.Errorf("%s: expected one YAML document", label)
	}
	var overlays, version *yaml.Node
	for key, value := range pairs(root.Content[0]) {
		switch key.Value {
		case "version":
			if !standalone {
				continue
			}
			if version != nil {
				return Layer{}, fmt.Errorf("%s: duplicate version at line %d", label, key.Line)
			}
			version = value
		case "gentoo_overlays":
			if overlays != nil {
				return Layer{}, fmt.Errorf("%s: duplicate gentoo_overlays at line %d", label, key.Line)
			}
			overlays = value
		default:
			if standalone {
				return Layer{}, fmt.Errorf("%s: unsupported root field at line %d", label, key.Line)
			}
		}
	}
	if standalone {
		var schema int
		if version == nil || version.Tag != "!!int" || version.Decode(&schema) != nil || schema != 1 {
			return Layer{}, fmt.Errorf("%s: expected publisher schema version 1", label)
		}
	}
	if overlays == nil || overlays.Tag == "!!null" {
		return result, nil
	}
	if overlays.Kind != yaml.SequenceNode {
		return Layer{}, fmt.Errorf("%s: gentoo_overlays must be a sequence", label)
	}
	for i, node := range overlays.Content {
		if err := validateEntry(label, i, node); err != nil {
			return Layer{}, err
		}
		result.entries = append(result.entries, node)
	}
	return result, nil
}

func validateEntry(label string, index int, node *yaml.Node) error {
	location := fmt.Sprintf("%s: gentoo_overlays[%d]", label, index)
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("%s must be a mapping", location)
	}
	if err := checkNodes(node); err != nil {
		return fmt.Errorf("%s: %w", location, err)
	}
	for _, keys := range [][]string{{"repository", "token"}, {"repository", "git", "private_key"}, {"repository", "pull_request", "token"}} {
		value := node
		for _, key := range keys {
			value = field(value, key)
		}
		if value != nil && value.Tag != "!!null" && (value.Kind != yaml.ScalarNode || value.Value != "") {
			return fmt.Errorf("%s: %s must use runtime credentials", location, strings.Join(keys, "."))
		}
		if value != nil {
			removeField(node, keys)
		}
	}
	encoded, err := yaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("%s: invalid mapping", location)
	}
	strict := yaml.NewDecoder(bytes.NewReader(encoded))
	strict.KnownFields(true)
	var overlay GentooOverlay
	if err := strict.Decode(&overlay); err != nil {
		return fmt.Errorf("%s at line %d: unsupported field or value type", location, node.Line)
	}
	if err := validateCredentials(overlay); err != nil {
		return fmt.Errorf("%s: %w", location, err)
	}
	return nil
}

func checkNodes(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		return fmt.Errorf("YAML aliases are unsupported in Gentoo preferences at line %d", node.Line)
	}
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]bool)
		for key := range pairs(node) {
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return fmt.Errorf("expected a string key at line %d", key.Line)
			}
			if seen[key.Value] {
				return fmt.Errorf("duplicate field at line %d", key.Line)
			}
			seen[key.Value] = true
		}
	}
	for _, child := range node.Content {
		if err := checkNodes(child); err != nil {
			return err
		}
	}
	return nil
}

func field(node *yaml.Node, name string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for key, value := range pairs(node) {
		if key.Value == name {
			return value
		}
	}
	return nil
}

func removeField(node *yaml.Node, keys []string) {
	for _, key := range keys[:len(keys)-1] {
		node = field(node, key)
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value == keys[len(keys)-1] {
			node.Content = append(node.Content[:i], node.Content[i+2:]...)
			return
		}
	}
}

func decodeEntry(node *yaml.Node) GentooOverlay {
	var entry GentooOverlay
	// Entries are type-checked while loading, before any preferences are merged.
	_ = node.Decode(&entry)
	return entry
}

func pairs(node *yaml.Node) iter.Seq2[*yaml.Node, *yaml.Node] {
	return func(yield func(*yaml.Node, *yaml.Node) bool) {
		for i := 0; i < len(node.Content); i += 2 {
			if !yield(node.Content[i], node.Content[i+1]) {
				return
			}
		}
	}
}
