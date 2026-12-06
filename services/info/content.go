package info

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"ruehrstaat-backend/errors"

	"github.com/google/uuid"
)

// MaxContentBytes bounds one text block's TipTap JSON.
const MaxContentBytes = 256 << 10

const maxNesting = 64

// The TipTap nodes and marks the frontend editor produces. Anything else is refused, never stripped.
var allowedNodes = map[string]bool{
	"doc": true, "paragraph": true, "text": true, "hardBreak": true,
	"bulletList": true, "orderedList": true, "listItem": true,
	"blockquote": true, "codeBlock": true, "horizontalRule": true,
	"table": true, "tableRow": true, "tableHeader": true, "tableCell": true,
	"docLink": true,
}

var allowedMarks = map[string]bool{
	"bold": true, "italic": true, "strike": true, "underline": true, "code": true, "link": true,
}

// Nodes after which the plain text gets a line break.
var blockNodes = map[string]bool{
	"paragraph": true, "listItem": true, "blockquote": true, "codeBlock": true, "tableCell": true, "tableHeader": true,
}

type pmMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

type pmNode struct {
	Type    string         `json:"type"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Content []pmNode       `json:"content,omitempty"`
	Marks   []pmMark       `json:"marks,omitempty"`
	Text    *string        `json:"text,omitempty"`
}

// ParsedContent is what the API derives from a text block: text for search and the linked documents.
type ParsedContent struct {
	PlainText   string
	LinkTargets []uuid.UUID
}

// EmptyContent is the content of a new text block.
const EmptyContent = `{"type":"doc","content":[{"type":"paragraph"}]}`

// ParseContent validates a text block's TipTap JSON.
func ParseContent(raw []byte) (*ParsedContent, *errors.RstError) {
	if len(raw) > MaxContentBytes {
		return nil, ErrContentTooLarge
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	root := pmNode{}
	if err := decoder.Decode(&root); err != nil || decoder.More() {
		return nil, ErrInvalidContent
	}
	if root.Type != "doc" {
		return nil, ErrInvalidContent
	}

	p := &parser{links: map[uuid.UUID]bool{}}
	if !p.walk(&root, 0) {
		return nil, ErrInvalidContent
	}
	result := &ParsedContent{PlainText: collapseText(p.text.String())}
	for id := range p.links {
		result.LinkTargets = append(result.LinkTargets, id)
	}
	return result, nil
}

type parser struct {
	text  strings.Builder
	links map[uuid.UUID]bool
}

func (p *parser) walk(n *pmNode, depth int) bool {
	if depth > maxNesting || !allowedNodes[n.Type] {
		return false
	}
	if (n.Type == "doc") != (depth == 0) {
		return false
	}
	if n.Type == "text" {
		if n.Text == nil || len(n.Content) > 0 {
			return false
		}
		for _, mark := range n.Marks {
			if !validMark(mark) {
				return false
			}
		}
		p.text.WriteString(*n.Text)
		return true
	}
	if n.Text != nil || len(n.Marks) > 0 {
		return false
	}

	switch n.Type {
	case "docLink":
		id, ok := n.Attrs["id"].(string)
		parsed, err := uuid.Parse(id)
		if !ok || err != nil || len(n.Content) > 0 {
			return false
		}
		p.links[parsed] = true
		return true
	case "hardBreak":
		p.text.WriteString("\n")
		return len(n.Content) == 0
	}

	for i := range n.Content {
		if !p.walk(&n.Content[i], depth+1) {
			return false
		}
	}
	if blockNodes[n.Type] {
		p.text.WriteString("\n")
	}
	return true
}

func validMark(mark pmMark) bool {
	if !allowedMarks[mark.Type] {
		return false
	}
	if mark.Type != "link" {
		return true
	}
	href, ok := mark.Attrs["href"].(string)
	if !ok {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}

func collapseText(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
