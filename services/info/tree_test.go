package info

import (
	"testing"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/google/uuid"
)

// Document used by the tests:
//
//	c1 (chapter)
//	  t1 (text)
//	  c2 (chapter)
//	    c3 (chapter)
//	      t2 (text)
//	i1 (image)
//	c4 (chapter)
type fixture struct {
	tree                           *Tree
	c1, c2, c3, c4, t1, t2, i1, nx uuid.UUID
}

func newFixture() fixture {
	f := fixture{c1: uuid.New(), c2: uuid.New(), c3: uuid.New(), c4: uuid.New(), t1: uuid.New(), t2: uuid.New(), i1: uuid.New(), nx: uuid.New()}
	p := func(id uuid.UUID) *uuid.UUID { return &id }
	f.tree = NewTree([]Node{
		{ID: f.c1, Type: entities.InfoBlockChapter, Position: 0},
		{ID: f.t1, ParentID: p(f.c1), Type: entities.InfoBlockText, Position: 0},
		{ID: f.c2, ParentID: p(f.c1), Type: entities.InfoBlockChapter, Position: 1},
		{ID: f.c3, ParentID: p(f.c2), Type: entities.InfoBlockChapter, Position: 0},
		{ID: f.t2, ParentID: p(f.c3), Type: entities.InfoBlockText, Position: 0},
		{ID: f.i1, Type: entities.InfoBlockImage, Position: 1},
		{ID: f.c4, Type: entities.InfoBlockChapter, Position: 2},
	})
	return f
}

func code(err *errors.RstError) string {
	if err == nil {
		return ""
	}
	return err.Code()
}

func TestCheckPlacement(t *testing.T) {
	f := newFixture()
	ptr := func(id uuid.UUID) *uuid.UUID { return &id }
	cases := []struct {
		name   string
		id     *uuid.UUID
		typ    entities.InfoBlockType
		parent *uuid.UUID
		want   string
	}{
		{"new text at the top", nil, entities.InfoBlockText, nil, ""},
		{"new text in a chapter", nil, entities.InfoBlockText, ptr(f.c3), ""},
		{"new chapter at depth 3", nil, entities.InfoBlockChapter, ptr(f.c2), ""},
		{"new chapter at depth 4", nil, entities.InfoBlockChapter, ptr(f.c3), ErrChapterTooDeep.Code()},
		{"into a text block", nil, entities.InfoBlockText, ptr(f.t1), ErrInvalidPlacement.Code()},
		{"into an image block", nil, entities.InfoBlockText, ptr(f.i1), ErrInvalidPlacement.Code()},
		{"into an unknown parent", nil, entities.InfoBlockText, ptr(f.nx), ErrInvalidPlacement.Code()},
		{"chapter into itself", ptr(f.c2), entities.InfoBlockChapter, ptr(f.c2), ErrInvalidPlacement.Code()},
		{"chapter into its descendant", ptr(f.c1), entities.InfoBlockChapter, ptr(f.c3), ErrInvalidPlacement.Code()},
		{"chapter with two levels under c4", ptr(f.c2), entities.InfoBlockChapter, ptr(f.c4), ""},
		{"chapter with two levels under c3's level", ptr(f.c4), entities.InfoBlockChapter, ptr(f.c3), ErrChapterTooDeep.Code()},
		{"three-level chapter under another chapter", ptr(f.c1), entities.InfoBlockChapter, ptr(f.c4), ErrChapterTooDeep.Code()},
		{"three-level chapter to the top", ptr(f.c2), entities.InfoBlockChapter, nil, ""},
		{"text deep inside", ptr(f.i1), entities.InfoBlockImage, ptr(f.c3), ""},
	}
	for _, c := range cases {
		if got := code(f.tree.CheckPlacement(c.id, c.typ, c.parent)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMoveWithinParent(t *testing.T) {
	f := newFixture()
	// top level is c1, i1, c4; move c4 to the front
	changes := f.tree.Move(f.c4, nil, 0)
	want := map[uuid.UUID]int{f.c4: 0, f.c1: 1, f.i1: 2}
	if len(changes) != len(want) {
		t.Fatalf("got %d changes, want %d: %v", len(changes), len(want), changes)
	}
	for id, pos := range want {
		if changes[id].Position != pos || changes[id].ParentID != nil {
			t.Errorf("block moved to %+v, want top-level position %d", changes[id], pos)
		}
	}
}

func TestMoveAcrossParents(t *testing.T) {
	f := newFixture()
	// move t1 out of c1 into c4 (empty)
	changes := f.tree.Move(f.t1, &f.c4, 5)
	if p := changes[f.t1]; p.ParentID == nil || *p.ParentID != f.c4 || p.Position != 0 {
		t.Fatalf("t1 placed at %+v", p)
	}
	if p := changes[f.c2]; p.ParentID == nil || *p.ParentID != f.c1 || p.Position != 0 {
		t.Fatalf("c2 should close the gap in c1, got %+v", p)
	}
	if len(changes) != 2 {
		t.Fatalf("unexpected changes: %v", changes)
	}
}

func TestMoveToSamePlaceChangesNothing(t *testing.T) {
	f := newFixture()
	if changes := f.tree.Move(f.i1, nil, 1); len(changes) != 0 {
		t.Fatalf("expected no changes, got %v", changes)
	}
}

func TestInsertAndRemove(t *testing.T) {
	f := newFixture()
	pos, changes := f.tree.Insert(nil, 1)
	if pos != 1 || changes[f.i1].Position != 2 || changes[f.c4].Position != 3 || len(changes) != 2 {
		t.Fatalf("insert at 1: pos %d, changes %v", pos, changes)
	}
	pos, changes = f.tree.Insert(&f.c1, 99)
	if pos != 2 || len(changes) != 0 {
		t.Fatalf("append to c1: pos %d, changes %v", pos, changes)
	}

	changes = f.tree.Remove(f.c1)
	if changes[f.i1].Position != 0 || changes[f.c4].Position != 1 || len(changes) != 2 {
		t.Fatalf("remove c1: %v", changes)
	}
	if subtree := f.tree.Subtree(f.c1); len(subtree) != 5 {
		t.Fatalf("subtree of c1 has %d blocks, want 5", len(subtree))
	}
}
