package graph

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// XmlElement is the little DOM this context needs, and the safety settings it needs it with.
//
// XML-aware, never a regular expression. A pom is read to find WHERE a version is set, and a
// line-based reader cannot tell a <version> inside <dependencyManagement> from one inside a
// plugin, or a commented-out block from a live one. The bump step edits by the location this
// parser produced, so a wrong location is a wrong edit in somebody else's repository.
//
// External entities are off and so is the DOCTYPE. Every document here comes off another service
// over HTTP; a parser that resolved entities would fetch whatever a repository's pom told it to.
// encoding/xml resolves no external entity at all, and a document with a DOCTYPE is refused, as
// the Java parser's disallow-doctype-decl refused it.
//
// Namespace-UNaware on purpose. A pom declares the maven namespace and a maven-metadata.xml does
// not, and the elements are looked up by their plain names in both. Namespace awareness would
// make the same lookup work for one and fail for the other. So an element's name is what the
// document wrote, prefix included.
type XmlElement struct {
	// Name is the element's name as written, prefix:local or local.
	Name string
	// nodes is the element's children in document order: *XmlElement or text (string). Comments
	// and processing instructions are not kept.
	nodes []any
}

// XmlRoot is the document's root element, or nil when it does not parse.
func XmlRoot(content string) *XmlElement {
	if isBlank(content) {
		return nil
	}
	root, err := parseXml(content)
	if err != nil {
		return nil
	}
	return root
}

func parseXml(content string) (*XmlElement, error) {
	decoder := xml.NewDecoder(strings.NewReader(content))
	decoder.Strict = true
	// The document arrives as text already; whatever encoding its declaration names, its bytes
	// are read as they are.
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	var root *XmlElement
	var open []*XmlElement
	for {
		token, err := decoder.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch typed := token.(type) {
		case xml.StartElement:
			element := &XmlElement{Name: rawName(typed.Name)}
			if len(open) == 0 {
				if root != nil {
					return nil, errors.New("content after the root element")
				}
				root = element
			} else {
				parent := open[len(open)-1]
				parent.nodes = append(parent.nodes, element)
			}
			open = append(open, element)
		case xml.EndElement:
			if len(open) == 0 || open[len(open)-1].Name != rawName(typed.Name) {
				return nil, errors.New("mismatched end element " + rawName(typed.Name))
			}
			open = open[:len(open)-1]
		case xml.CharData:
			if len(open) == 0 {
				if len(bytes.TrimSpace(typed)) > 0 {
					return nil, errors.New("text outside the root element")
				}
				continue
			}
			parent := open[len(open)-1]
			parent.nodes = append(parent.nodes, string(typed))
		case xml.Directive:
			if bytes.HasPrefix(bytes.TrimSpace(typed), []byte("DOCTYPE")) {
				return nil, errors.New("a DOCTYPE is disallowed")
			}
		}
	}
	if root == nil || len(open) > 0 {
		return nil, errors.New("no complete root element")
	}
	return root, nil
}

func rawName(name xml.Name) string {
	if name.Space == "" {
		return name.Local
	}
	return name.Space + ":" + name.Local
}

// Child is the first direct child element of that name, or nil.
func (e *XmlElement) Child(name string) *XmlElement {
	found := e.Children(name)
	if len(found) == 0 {
		return nil
	}
	return found[0]
}

// Children is every DIRECT child element of that name — never a descendant, which is what keeps
// a plugin's <dependencies> out of the project's.
func (e *XmlElement) Children(name string) []*XmlElement {
	if e == nil {
		return nil
	}
	var found []*XmlElement
	for _, node := range e.nodes {
		if element, ok := node.(*XmlElement); ok && element.Name == name {
			found = append(found, element)
		}
	}
	return found
}

// Elements is every direct child element, whatever its name.
func (e *XmlElement) Elements() []*XmlElement {
	if e == nil {
		return nil
	}
	var found []*XmlElement
	for _, node := range e.nodes {
		if element, ok := node.(*XmlElement); ok {
			found = append(found, element)
		}
	}
	return found
}

// ChildText is the text of the first direct child of that name, and false when there is none.
func (e *XmlElement) ChildText(name string) (string, bool) {
	element := e.Child(name)
	if element == nil {
		return "", false
	}
	return element.Text(), true
}

// Text is an element's own text, children's text included, comments excluded.
func (e *XmlElement) Text() string {
	var text strings.Builder
	e.appendText(&text)
	return text.String()
}

func (e *XmlElement) appendText(text *strings.Builder) {
	for _, node := range e.nodes {
		switch typed := node.(type) {
		case string:
			text.WriteString(typed)
		case *XmlElement:
			typed.appendText(text)
		}
	}
}
