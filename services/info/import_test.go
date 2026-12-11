package info

import (
	"encoding/json"
	"testing"

	"ruehrstaat-backend/db/entities"

	"github.com/google/uuid"
)

func paragraph(text string) json.RawMessage {
	return json.RawMessage(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"` + text + `"}]}]}`)
}

func TestFlattenImportLaysOutTheTree(t *testing.T) {
	target := uuid.New()
	linked := json.RawMessage(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"docLink","attrs":{"id":"` + target.String() + `"}}]}]}`)
	rows, err := FlattenImport([]ImportBlock{
		{Type: entities.InfoBlockText, Content: paragraph("Intro")},
		{Type: entities.InfoBlockChapter, Heading: "One", Blocks: []ImportBlock{
			{Type: entities.InfoBlockText, Content: linked},
			{Type: entities.InfoBlockChapter, Heading: "One.One", Blocks: []ImportBlock{
				{Type: entities.InfoBlockImage, Caption: "Shot"},
			}},
		}},
		{Type: entities.InfoBlockText},
	})
	if err != nil {
		t.Fatal(err.Message())
	}
	if len(rows) != 6 {
		t.Fatalf("%d rows, want 6", len(rows))
	}
	chapter, nested := rows[1], rows[3]
	checks := []struct {
		name   string
		row    FlatBlock
		parent *uuid.UUID
		pos    int
	}{
		{"intro", rows[0], nil, 0},
		{"chapter", chapter, nil, 1},
		{"linked text", rows[2], &chapter.ID, 0},
		{"section", nested, &chapter.ID, 1},
		{"image", rows[4], &nested.ID, 0},
		{"empty text", rows[5], nil, 2},
	}
	for _, check := range checks {
		if check.row.Position != check.pos {
			t.Errorf("%s: position %d, want %d", check.name, check.row.Position, check.pos)
		}
		if (check.parent == nil) != (check.row.ParentID == nil) || (check.parent != nil && *check.parent != *check.row.ParentID) {
			t.Errorf("%s: wrong parent", check.name)
		}
	}
	if rows[0].Parsed.PlainText != "Intro" {
		t.Errorf("plain text %q", rows[0].Parsed.PlainText)
	}
	if links := rows[2].Parsed.LinkTargets; len(links) != 1 || links[0] != target {
		t.Errorf("links %v", links)
	}
	if rows[5].Content == nil || *rows[5].Content != EmptyContent {
		t.Error("a text block without content does not get the empty content")
	}
	if rows[4].Caption != "Shot" || rows[4].Content != nil {
		t.Error("the image block is wrong")
	}
}

func TestFlattenImportRefuses(t *testing.T) {
	deep := ImportBlock{Type: entities.InfoBlockChapter, Blocks: []ImportBlock{{Type: entities.InfoBlockChapter, Blocks: []ImportBlock{{Type: entities.InfoBlockChapter, Blocks: []ImportBlock{{Type: entities.InfoBlockChapter}}}}}}}
	long := make([]byte, 121)
	for i := range long {
		long[i] = 'x'
	}
	cases := map[string]struct {
		blocks []ImportBlock
		want   string
	}{
		"unknown type":         {[]ImportBlock{{Type: "video"}}, ErrInvalidBlockType.Code()},
		"four chapter levels":  {[]ImportBlock{deep}, ErrChapterTooDeep.Code()},
		"children of a text":   {[]ImportBlock{{Type: entities.InfoBlockText, Blocks: []ImportBlock{{Type: entities.InfoBlockText}}}}, ErrInvalidPlacement.Code()},
		"heading on a text":    {[]ImportBlock{{Type: entities.InfoBlockText, Heading: "x"}}, ErrFieldNotForType.Code()},
		"content on a chapter": {[]ImportBlock{{Type: entities.InfoBlockChapter, Content: paragraph("x")}}, ErrFieldNotForType.Code()},
		"content on an image":  {[]ImportBlock{{Type: entities.InfoBlockImage, Content: paragraph("x")}}, ErrFieldNotForType.Code()},
		"long heading":         {[]ImportBlock{{Type: entities.InfoBlockChapter, Heading: string(long)}}, ErrInvalidHeading.Code()},
		"unsupported content":  {[]ImportBlock{{Type: entities.InfoBlockText, Content: json.RawMessage(`{"type":"doc","content":[{"type":"heading"}]}`)}}, ErrInvalidContent.Code()},
		"content isn't a doc":  {[]ImportBlock{{Type: entities.InfoBlockText, Content: json.RawMessage(`"text"`)}}, ErrInvalidContent.Code()},
		"caption on a chapter": {[]ImportBlock{{Type: entities.InfoBlockChapter, Caption: "x"}}, ErrFieldNotForType.Code()},
		"children of an image": {[]ImportBlock{{Type: entities.InfoBlockImage, Blocks: []ImportBlock{{Type: entities.InfoBlockImage}}}}, ErrInvalidPlacement.Code()},
	}
	for name, tc := range cases {
		if _, err := FlattenImport(tc.blocks); err == nil || err.Code() != tc.want {
			got := "nil"
			if err != nil {
				got = err.Code()
			}
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}

	many := make([]ImportBlock, MaxImportBlocks+1)
	for i := range many {
		many[i] = ImportBlock{Type: entities.InfoBlockImage}
	}
	if _, err := FlattenImport(many); err == nil || err.Code() != ErrImportTooLarge.Code() {
		t.Error("too many blocks are accepted")
	}
}
