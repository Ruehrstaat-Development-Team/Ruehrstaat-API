package info

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestParseContentExtractsTextAndLinks(t *testing.T) {
	target := uuid.New()
	raw := `{"type":"doc","content":[
		{"type":"paragraph","content":[
			{"type":"text","text":"Load  tritium","marks":[{"type":"bold"}]},
			{"type":"text","text":" first, see "},
			{"type":"docLink","attrs":{"id":"` + target.String() + `"}},
			{"type":"hardBreak"},
			{"type":"text","text":"Docs","marks":[{"type":"link","attrs":{"href":"https://inara.cz","target":"_blank"}}]}
		]},
		{"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"Item"}]}]}]},
		{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","attrs":{"colspan":1},"content":[{"type":"paragraph","content":[{"type":"text","text":"Head"}]}]}]}]}
	]}`
	parsed, err := ParseContent([]byte(raw))
	if err != nil {
		t.Fatal(err.Message())
	}
	if want := "Load tritium first, see\nDocs\nItem\nHead"; parsed.PlainText != want {
		t.Fatalf("plain text %q, want %q", parsed.PlainText, want)
	}
	if len(parsed.LinkTargets) != 1 || parsed.LinkTargets[0] != target {
		t.Fatalf("links %v", parsed.LinkTargets)
	}

	if _, err := ParseContent([]byte(EmptyContent)); err != nil {
		t.Fatalf("the empty content is refused: %s", err.Message())
	}
}

func TestParseContentRefusesUnsupported(t *testing.T) {
	cases := map[string]string{
		"not json":          `{"type":"doc"`,
		"not a doc":         `{"type":"paragraph"}`,
		"nested doc":        `{"type":"doc","content":[{"type":"doc"}]}`,
		"unknown node":      `{"type":"doc","content":[{"type":"image","attrs":{"src":"x"}}]}`,
		"heading":           `{"type":"doc","content":[{"type":"heading","attrs":{"level":1}}]}`,
		"unknown mark":      `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"highlight"}]}]}]}`,
		"javascript link":   `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"link","attrs":{"href":"javascript:alert(1)"}}]}]}]}`,
		"relative link":     `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"link","attrs":{"href":"/admin"}}]}]}]}`,
		"link without url":  `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"link"}]}]}]}`,
		"bad doc link":      `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"docLink","attrs":{"id":"nope"}}]}]}`,
		"unknown field":     `{"type":"doc","content":[],"html":"<b>x</b>"}`,
		"text without text": `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text"}]}]}`,
		"trailing data":     `{"type":"doc"}{"type":"doc"}`,
	}
	for name, raw := range cases {
		if _, err := ParseContent([]byte(raw)); err == nil || err.Code() != ErrInvalidContent.Code() {
			t.Errorf("%s: accepted or wrong error", name)
		}
	}

	big := `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"` + strings.Repeat("a", MaxContentBytes) + `"}]}]}`
	if _, err := ParseContent([]byte(big)); err == nil || err.Code() != ErrContentTooLarge.Code() {
		t.Error("an oversized block was accepted")
	}

	deep := strings.Repeat(`{"type":"blockquote","content":[`, maxNesting+1) + `{"type":"paragraph"}` + strings.Repeat(`]}`, maxNesting+1)
	if _, err := ParseContent([]byte(`{"type":"doc","content":[` + deep + `]}`)); err == nil {
		t.Error("too deep nesting was accepted")
	}
}

func TestMailtoLinksAreAllowed(t *testing.T) {
	raw := `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"link","attrs":{"href":"mailto:squadron@example.test"}}]}]}]}`
	if _, err := ParseContent([]byte(raw)); err != nil {
		t.Fatal(err.Message())
	}
}
