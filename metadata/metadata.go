// Package metadata edits the managed fields of Gentoo package metadata XML.
package metadata

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/arran4/gentoo-overlay-publisher/config"
)

type metadataNodeKind uint8

const (
	metadataElementNode metadataNodeKind = iota
	metadataTextNode
	metadataCommentNode
	metadataInstructionNode
)

type metadataNode struct {
	kind     metadataNodeKind
	name     xml.Name
	attrs    []xml.Attr
	text     string
	children []*metadataNode
	parsed   bool
	// The decoder supplies lexical prefixes. Track the default namespace
	// separately to tell which unprefixed elements are Gentoo fields.
	namespace string
}

// Metadata is an ordered XML tree. Managed maintainer, USE, and upstream
// fields are updated in place, while unknown elements, attributes, child
// content, comments, and sibling ordering remain intact.
type Metadata struct {
	root     *metadataNode
	prologue []byte
	epilogue []byte
}

func NewMetadata() *Metadata {
	return &Metadata{
		root:     newMetadataElement("pkgmetadata"),
		prologue: []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE pkgmetadata SYSTEM \"https://www.gentoo.org/dtd/metadata.dtd\">\n"),
		epilogue: []byte("\n"),
	}
}

func ParseMetadata(content []byte) (*Metadata, error) {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	var document Metadata
	for {
		offset := decoder.InputOffset()
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			if document.root == nil {
				return nil, errors.New("metadata.xml has no root element")
			}
			return &document, nil
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if document.root != nil || value.Name != (xml.Name{Local: "pkgmetadata"}) {
				return nil, errors.New("metadata.xml must contain exactly one pkgmetadata element")
			}
			document.root, err = parseMetadataElement(decoder, value, "")
			if err != nil {
				return nil, err
			}
			if document.root.namespace != "" {
				return nil, errors.New("metadata.xml must have an unqualified pkgmetadata root")
			}
			document.prologue = bytes.Clone(content[:offset])
			document.epilogue = bytes.Clone(content[decoder.InputOffset():])
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return nil, errors.New("metadata.xml contains data outside the root element")
			}
		case xml.EndElement:
			return nil, errors.New("metadata.xml contains an end element outside the root")
		}
	}
}

func parseMetadataElement(decoder *xml.Decoder, start xml.StartElement, namespace string) (*metadataNode, error) {
	for _, attr := range start.Attr {
		if attr.Name == (xml.Name{Local: "xmlns"}) {
			namespace = attr.Value
		}
	}
	node := &metadataNode{kind: metadataElementNode, name: start.Name, attrs: slices.Clone(start.Attr), parsed: true, namespace: namespace}
	for {
		token, err := decoder.RawToken()
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			child, err := parseMetadataElement(decoder, value, namespace)
			if err != nil {
				return nil, err
			}
			node.children = append(node.children, child)
		case xml.CharData:
			node.children = append(node.children, &metadataNode{kind: metadataTextNode, text: string(value)})
		case xml.Comment:
			node.children = append(node.children, &metadataNode{kind: metadataCommentNode, text: string(value)})
		case xml.ProcInst:
			node.children = append(node.children, &metadataNode{kind: metadataInstructionNode, name: xml.Name{Local: value.Target}, text: string(value.Inst)})
		case xml.Directive:
			return nil, errors.New("metadata.xml contains a directive inside pkgmetadata")
		case xml.EndElement:
			if value.Name != start.Name {
				return nil, errors.New("metadata.xml contains mismatched elements")
			}
			return node, nil
		}
	}
}

func (m *Metadata) AddMaintainers(maintainers []config.Maintainer) error {
	for _, maintainer := range maintainers {
		if maintainer.Email == "" {
			return errors.New("maintainer email is required")
		}
		if typ := maintainer.Type; typ != "" && typ != "person" && typ != "project" {
			return fmt.Errorf("invalid gentoo maintainer type %q: must be person or project", typ)
		}
	}

	m.ensureRoot()
	for _, maintainer := range maintainers {
		typ := maintainer.Type
		if typ == "" {
			typ = "person"
		}

		node := m.unrestrictedMaintainer(maintainer.Email)
		if node == nil {
			node = newMetadataElement("maintainer", xml.Attr{Name: xml.Name{Local: "type"}, Value: typ})
			node.children = append(node.children, metadataTextElement("email", maintainer.Email))
			m.root.appendElement(node)
		} else {
			node.setAttr("type", typ)
		}
		if maintainer.Name != "" {
			node.setChildText("name", maintainer.Name)
		}
	}
	return nil
}

func (m *Metadata) unrestrictedMaintainer(email string) *metadataNode {
	for _, node := range m.root.elements("maintainer") {
		if !node.isRestricted() && node.childText("email") == email {
			return node
		}
	}
	return nil
}

func (m *Metadata) MaintainerEmails() []string {
	m.ensureRoot()
	var result []string
	for _, node := range m.root.elements("maintainer") {
		if email := node.childText("email"); email != "" {
			result = append(result, email)
		}
	}
	return result
}

func (m *Metadata) AddUseFlags(flags []config.UseFlag) {
	configured := map[string]string{}
	for _, flag := range flags {
		if flag.Description != "" {
			configured[strings.TrimLeft(flag.Flag, "+-")] = flag.Description
		}
	}
	if len(configured) == 0 {
		return
	}

	m.ensureRoot()
	use := m.defaultUseBlock()
	if use == nil {
		use = newMetadataElement("use")
		m.root.appendElement(use)
	}
	names := make([]string, 0, len(configured))
	for name := range configured {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		flag := use.unrestrictedFlag(name)
		if flag == nil {
			flag = newMetadataElement("flag", xml.Attr{Name: xml.Name{Local: "name"}, Value: name})
			use.appendElement(flag)
		}
		flag.setText(configured[name])
	}
}

func (m *Metadata) defaultUseBlock() *metadataNode {
	var english *metadataNode
	for _, block := range m.root.elements("use") {
		lang, explicit := block.attribute(xml.Name{Local: "lang"})
		xmlLang, xmlExplicit := block.attribute(xml.Name{Space: "xml", Local: "lang"})
		if !explicit && !xmlExplicit {
			return block
		}
		if english == nil && (!explicit || strings.EqualFold(lang, "en")) &&
			(!xmlExplicit || strings.EqualFold(xmlLang, "en")) {
			english = block
		}
	}
	return english
}

func (m *Metadata) SetLongDescription(desc string) {
	m.ensureRoot()
	if desc == "" {
		return
	}
	for _, child := range m.root.elements("longdescription") {
		if len(child.attrs) == 0 {
			child.setText(desc)
			return
		}
	}
	node := metadataTextElement("longdescription", desc)
	m.root.appendElement(node)
}

func normalizeRemoteID(rid config.RemoteID) (config.RemoteID, error) {
	rid.Type = strings.TrimSpace(rid.Type)
	rid.ID = strings.TrimSpace(rid.ID)
	if rid.Type == "" {
		return rid, fmt.Errorf("type is required for id %q", rid.ID)
	}
	if rid.ID == "" {
		return rid, fmt.Errorf("id is required for type %q", rid.Type)
	}
	return rid, nil
}

func (m *Metadata) SetUpstream(bugsTo, doc string, remoteIDs []config.RemoteID) error {
	m.ensureRoot()
	if bugsTo == "" && doc == "" && len(remoteIDs) == 0 {
		return nil
	}

	var normalizedRIDs []config.RemoteID
	for i, rid := range remoteIDs {
		n, err := normalizeRemoteID(rid)
		if err != nil {
			return fmt.Errorf("remote_ids[%d] is invalid: %w", i, err)
		}
		normalizedRIDs = append(normalizedRIDs, n)
	}

	upstream := m.root.firstElement("upstream")
	if upstream == nil {
		upstream = newMetadataElement("upstream")
		m.root.appendElement(upstream)
	}
	if bugsTo != "" {
		upstream.setChildText("bugs-to", bugsTo)
	}
	if doc != "" {
		found := false
		for _, child := range upstream.elements("doc") {
			if len(child.attrs) == 0 {
				child.setText(doc)
				found = true
				break
			}
		}
		if !found {
			child := metadataTextElement("doc", doc)
			upstream.appendElement(child)
		}
	}
	for _, rid := range normalizedRIDs {
		found := false
		for _, child := range upstream.elements("remote-id") {
			for _, attr := range child.attrs {
				if attr.Name == (xml.Name{Local: "type"}) && attr.Value == rid.Type && child.textContent() == rid.ID {
					found = true
					break
				}
			}
		}

		if !found {
			child := metadataTextElement("remote-id", rid.ID)
			child.setAttr("type", rid.Type)
			upstream.appendElement(child)
		}
	}
	return nil
}

func (m *Metadata) Render() ([]byte, error) {
	if m == nil || m.root == nil {
		m = NewMetadata()
	}
	var body bytes.Buffer
	body.Write(m.prologue)
	encoder := xml.NewEncoder(&body)
	if err := encodeMetadataNode(encoder, &body, m.root, 0); err != nil {
		return nil, err
	}
	if err := encoder.Flush(); err != nil {
		return nil, err
	}
	body.Write(m.epilogue)
	return body.Bytes(), nil
}

func (m *Metadata) Marshal() ([]byte, error) { return m.Render() }

func (m *Metadata) ensureRoot() {
	if m.root == nil {
		*m = *NewMetadata()
	}
}

func encodeMetadataNode(encoder *xml.Encoder, output *bytes.Buffer, node *metadataNode, depth int) error {
	switch node.kind {
	case metadataTextNode:
		if strings.Trim(node.text, " \t\n") == "" {
			return writeMetadataWhitespace(encoder, output, node.text)
		}
		return encoder.EncodeToken(xml.CharData(node.text))
	case metadataCommentNode:
		return encoder.EncodeToken(xml.Comment(node.text))
	case metadataInstructionNode:
		return encoder.EncodeToken(xml.ProcInst{Target: node.name.Local, Inst: []byte(node.text)})
	}
	start := xml.StartElement{Name: encodedName(node.name), Attr: slices.Clone(node.attrs)}
	for i := range start.Attr {
		start.Attr[i].Name = encodedName(start.Attr[i].Name)
	}
	if err := encoder.EncodeToken(start); err != nil {
		return err
	}
	// Only generated containers need indentation. Parsed character data
	// already records the spacing, including spaces between inline tags.
	indent := !node.parsed && len(node.children) > 0 && node.children[0].kind == metadataElementNode
	for _, child := range node.children {
		if indent {
			if err := writeMetadataWhitespace(encoder, output, "\n"+strings.Repeat("\t", depth+1)); err != nil {
				return err
			}
		}
		if err := encodeMetadataNode(encoder, output, child, depth+1); err != nil {
			return err
		}
	}
	if indent {
		if err := writeMetadataWhitespace(encoder, output, "\n"+strings.Repeat("\t", depth)); err != nil {
			return err
		}
	}
	return encoder.EncodeToken(start.End())
}

func writeMetadataWhitespace(encoder *xml.Encoder, output *bytes.Buffer, whitespace string) error {
	// The XML encoder escapes tabs in character data. Keep indentation and
	// whitespace-only inline text in their ordinary XML spelling instead.
	if err := encoder.Flush(); err != nil {
		return err
	}
	output.WriteString(whitespace)
	return nil
}

func encodedName(name xml.Name) xml.Name {
	if name.Space != "" {
		// RawToken uses Space for the prefix, whereas Encoder interprets it
		// as a namespace URI. Write the qualified name with its original prefix.
		return xml.Name{Local: name.Space + ":" + name.Local}
	}
	return name
}

func newMetadataElement(name string, attrs ...xml.Attr) *metadataNode {
	return &metadataNode{kind: metadataElementNode, name: xml.Name{Local: name}, attrs: slices.Clone(attrs)}
}

func metadataTextElement(name, value string) *metadataNode {
	node := newMetadataElement(name)
	node.setText(value)
	return node
}

func (n *metadataNode) setAttr(name, value string) {
	for i, attr := range n.attrs {
		if attr.Name == (xml.Name{Local: name}) {
			n.attrs[i].Value = value
			return
		}
	}
	n.attrs = append(n.attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}

func (n *metadataNode) elements(name string) []*metadataNode {
	var result []*metadataNode
	for _, child := range n.children {
		if child.kind == metadataElementNode && child.namespace == "" && child.name == (xml.Name{Local: name}) {
			result = append(result, child)
		}
	}
	return result
}

func (n *metadataNode) firstElement(name string) *metadataNode {
	elements := n.elements(name)
	if len(elements) == 0 {
		return nil
	}
	return elements[0]
}

func (n *metadataNode) unrestrictedFlag(name string) *metadataNode {
	for _, flag := range n.elements("flag") {
		if value, ok := flag.attribute(xml.Name{Local: "name"}); ok && value == name && !flag.isRestricted() {
			return flag
		}
	}
	return nil
}

func (n *metadataNode) isRestricted() bool {
	_, restricted := n.attribute(xml.Name{Local: "restrict"})
	return restricted
}

func (n *metadataNode) attribute(name xml.Name) (string, bool) {
	for _, attr := range n.attrs {
		if attr.Name == name {
			return attr.Value, true
		}
	}
	return "", false
}

func (n *metadataNode) childText(name string) string {
	child := n.firstElement(name)
	if child == nil {
		return ""
	}
	return child.textContent()
}

func (n *metadataNode) textContent() string {
	var result strings.Builder
	for _, child := range n.children {
		if child.kind == metadataTextNode {
			result.WriteString(child.text)
		}
	}
	return strings.TrimSpace(result.String())
}

func (n *metadataNode) setChildText(name, value string) {
	child := n.firstElement(name)
	if child == nil {
		child = newMetadataElement(name)
		n.appendElement(child)
	}
	child.setText(value)
}

func (n *metadataNode) appendElement(child *metadataNode) {
	last := len(n.children) - 1
	if last >= 0 && isIndentation(n.children[last]) {
		spacing := n.children[last].text + "\t"
		if last >= 2 && isIndentation(n.children[last-2]) {
			spacing = n.children[last-2].text
		}
		n.children = slices.Insert(n.children, last, &metadataNode{kind: metadataTextNode, text: spacing}, child)
		return
	}
	n.children = append(n.children, child)
}

func isIndentation(node *metadataNode) bool {
	return node.kind == metadataTextNode && strings.TrimSpace(node.text) == "" && strings.Contains(node.text, "\n")
}

func (n *metadataNode) setText(value string) {
	result := n.children[:0]
	inserted := false
	for _, child := range n.children {
		if child.kind != metadataTextNode {
			result = append(result, child)
			continue
		}
		if !inserted {
			result = append(result, &metadataNode{kind: metadataTextNode, text: value})
			inserted = true
		}
	}
	if !inserted {
		result = append([]*metadataNode{{kind: metadataTextNode, text: value}}, result...)
	}
	n.children = result
}
