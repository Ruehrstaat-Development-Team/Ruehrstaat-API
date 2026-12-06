package info

import (
	"sort"

	"ruehrstaat-backend/db/entities"
	"ruehrstaat-backend/errors"

	"github.com/google/uuid"
)

// MaxChapterDepth: chapters (1), sections (1.1) and subsections (1.1.1).
const MaxChapterDepth = 3

// Node is the part of a block the tree rules need.
type Node struct {
	ID       uuid.UUID
	ParentID *uuid.UUID
	Type     entities.InfoBlockType
	Position int
}

// Placement is where a block ends up.
type Placement struct {
	ParentID *uuid.UUID
	Position int
}

// Tree is a document's blocks, as a forest ordered by position.
type Tree struct {
	byID     map[uuid.UUID]*Node
	children map[uuid.UUID][]*Node // uuid.Nil holds the root blocks
}

func parentKey(parent *uuid.UUID) uuid.UUID {
	if parent == nil {
		return uuid.Nil
	}
	return *parent
}

func NewTree(nodes []Node) *Tree {
	t := &Tree{byID: map[uuid.UUID]*Node{}, children: map[uuid.UUID][]*Node{}}
	for i := range nodes {
		n := nodes[i]
		t.byID[n.ID] = &n
	}
	for _, n := range t.byID {
		k := parentKey(n.ParentID)
		t.children[k] = append(t.children[k], n)
	}
	for _, list := range t.children {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Position != list[j].Position {
				return list[i].Position < list[j].Position
			}
			return list[i].ID.String() < list[j].ID.String()
		})
	}
	return t
}

func (t *Tree) Get(id uuid.UUID) *Node { return t.byID[id] }

// Subtree returns id and all its descendants.
func (t *Tree) Subtree(id uuid.UUID) []uuid.UUID {
	out := []uuid.UUID{id}
	for _, child := range t.children[id] {
		out = append(out, t.Subtree(child.ID)...)
	}
	return out
}

// chapterDepth counts the chapters from the root down to parent (nil: 0).
func (t *Tree) chapterDepth(parent *uuid.UUID) int {
	depth := 0
	for cur := parent; cur != nil; {
		n := t.byID[*cur]
		if n == nil {
			break
		}
		depth++
		cur = n.ParentID
	}
	return depth
}

// chapterHeight is how many chapter levels a chapter brings along, itself included.
func (t *Tree) chapterHeight(id uuid.UUID) int {
	height := 0
	for _, child := range t.children[id] {
		if child.Type == entities.InfoBlockChapter {
			height = max(height, t.chapterHeight(child.ID))
		}
	}
	return height + 1
}

// CheckPlacement validates putting a block of type typ under parent (nil: top level). id is the block
// being moved, or nil for a new block.
func (t *Tree) CheckPlacement(id *uuid.UUID, typ entities.InfoBlockType, parent *uuid.UUID) *errors.RstError {
	if parent != nil {
		p := t.byID[*parent]
		if p == nil || p.Type != entities.InfoBlockChapter {
			return ErrInvalidPlacement
		}
		if id != nil {
			for cur := parent; cur != nil; {
				if *cur == *id {
					return ErrInvalidPlacement // into itself or its own subtree
				}
				n := t.byID[*cur]
				if n == nil {
					break
				}
				cur = n.ParentID
			}
		}
	}
	if typ == entities.InfoBlockChapter {
		height := 1
		if id != nil {
			height = t.chapterHeight(*id)
		}
		if t.chapterDepth(parent)+height > MaxChapterDepth {
			return ErrChapterTooDeep
		}
	}
	return nil
}

func (t *Tree) siblingsWithout(parent *uuid.UUID, id uuid.UUID) []uuid.UUID {
	out := []uuid.UUID{}
	for _, n := range t.children[parentKey(parent)] {
		if n.ID != id {
			out = append(out, n.ID)
		}
	}
	return out
}

func insertAt(list []uuid.UUID, id uuid.UUID, index int) []uuid.UUID {
	index = max(0, min(index, len(list)))
	out := make([]uuid.UUID, 0, len(list)+1)
	out = append(out, list[:index]...)
	out = append(out, id)
	return append(out, list[index:]...)
}

func samePlacement(n *Node, parent *uuid.UUID, position int) bool {
	return n != nil && n.Position == position && parentKey(n.ParentID) == parentKey(parent)
}

// Move places an existing block at index among parent's children (counted without the block itself)
// and returns the blocks whose placement changes, the moved one included. Call CheckPlacement first.
func (t *Tree) Move(id uuid.UUID, parent *uuid.UUID, index int) map[uuid.UUID]Placement {
	changes := map[uuid.UUID]Placement{}
	node := t.byID[id]
	if node == nil {
		return changes
	}
	record := func(list []uuid.UUID, p *uuid.UUID) {
		for i, sibling := range list {
			if sibling == id || !samePlacement(t.byID[sibling], p, i) {
				changes[sibling] = Placement{ParentID: p, Position: i}
			}
		}
	}
	if parentKey(node.ParentID) != parentKey(parent) {
		record(t.siblingsWithout(node.ParentID, id), node.ParentID)
	}
	record(insertAt(t.siblingsWithout(parent, id), id, index), parent)
	if samePlacement(node, parent, changes[id].Position) {
		delete(changes, id)
	}
	return changes
}

// Insert returns the position of a new block at index among parent's children, and the siblings it shifts.
func (t *Tree) Insert(parent *uuid.UUID, index int) (int, map[uuid.UUID]Placement) {
	list := t.siblingsWithout(parent, uuid.Nil)
	index = max(0, min(index, len(list)))
	changes := map[uuid.UUID]Placement{}
	for i, sibling := range list[index:] {
		changes[sibling] = Placement{ParentID: parent, Position: index + i + 1}
	}
	return index, changes
}

// Remove returns the new placements of the siblings that close the gap left by removing id.
func (t *Tree) Remove(id uuid.UUID) map[uuid.UUID]Placement {
	changes := map[uuid.UUID]Placement{}
	node := t.byID[id]
	if node == nil {
		return changes
	}
	for i, sibling := range t.siblingsWithout(node.ParentID, id) {
		if !samePlacement(t.byID[sibling], node.ParentID, i) {
			changes[sibling] = Placement{ParentID: node.ParentID, Position: i}
		}
	}
	return changes
}
