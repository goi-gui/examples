package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

type kanbanCard struct {
	ID          int    `goi:"id"`
	Title       string `goi:"title"`
	Desc        string `goi:"desc"`
	Tag         string `goi:"tag"`
	Priority    string `goi:"priority"`
	Attachments int    `goi:"attachments"`
}

type board struct {
	backlog []kanbanCard
	ready   []kanbanCard
	doing   []kanbanCard
	done    []kanbanCard
	next    int
	last    string

	editorOpen    bool
	editorHeading string
	editingID     int
	editColumn    string
	draftTitle    string
	draftDesc     string
	draftTag      string
	draftPriority string
}

func newBoard() *board {
	b := &board{next: 1, last: "Drag a card, or drop a file on one"}
	b.addCard("backlog", "Design onboarding", "A first-run walkthrough for the board.", "design", "High")
	b.addCard("backlog", "API rate limits", "Return 429 with a retry window.", "api", "Medium")
	b.addCard("backlog", "Dark mode audit", "Check contrast on the card surface.", "ui", "Low")
	b.addCard("backlog", "Export CSV", "Download the current board as a table.", "data", "Medium")
	b.addCard("backlog", "Keyboard shortcuts", "Move a card without the pointer.", "a11y", "High")
	b.addCard("backlog", "Offline cache", "Keep the last board on disk.", "core", "Low")
	b.addCard("backlog", "Drag preview", "The ghost should follow the pointer.", "ui", "High")
	b.addCard("backlog", "Column limits", "A soft cap with a warning.", "core", "Low")

	b.addCard("ready", "Search empty state", "Show recent boards when nothing matches.", "ui", "Medium")
	b.addCard("ready", "Retry banner", "A recoverable socket error, one click.", "api", "High")
	b.addCard("ready", "Font fallback", "Keep the same metrics when a face is missing.", "type", "Low")
	b.addCard("ready", "Drop attachments", "Accept a file on a card.", "files", "Medium")

	b.addCard("doing", "Kanban drag", "Reorder and move cards between columns.", "dnd", "High")
	b.addCard("doing", "Store history", "Undo the last move.", "core", "Medium")
	b.addCard("doing", "File picker", "Pick an asset for a card.", "files", "Low")

	b.addCard("done", "Release v0.41", "Windowed lists and flip moves.", "release", "Medium")
	b.addCard("done", "Window memory", "Remember the last size and position.", "core", "Low")
	return b
}

func (b *board) addCard(column, title, desc, tag, priority string) {
	p := kanbanCard{ID: b.next, Title: title, Desc: desc, Tag: tag, Priority: priority}
	b.next++
	b.insert(column, p, len(*b.column(column)))
}

func (b *board) column(name string) *[]kanbanCard {
	switch name {
	case "backlog":
		return &b.backlog
	case "ready":
		return &b.ready
	case "doing":
		return &b.doing
	default:
		return &b.done
	}
}

func (b *board) insert(column string, p kanbanCard, index int) {
	items := b.column(column)
	if index < 0 || index > len(*items) {
		index = len(*items)
	}
	*items = append(*items, kanbanCard{})
	copy((*items)[index+1:], (*items)[index:])
	(*items)[index] = p
}

func (b *board) remove(id int) (kanbanCard, bool) {
	for _, name := range []string{"backlog", "ready", "doing", "done"} {
		items := b.column(name)
		for i, p := range *items {
			if p.ID != id {
				continue
			}
			*items = append((*items)[:i], (*items)[i+1:]...)
			return p, true
		}
	}
	return kanbanCard{}, false
}

func (b *board) find(id int) (string, *kanbanCard) {
	for _, name := range []string{"backlog", "ready", "doing", "done"} {
		items := b.column(name)
		for i := range *items {
			if (*items)[i].ID == id {
				return name, &(*items)[i]
			}
		}
	}
	return "", nil
}

func (b *board) attach(id int, path string) {
	_, p := b.find(id)
	if p == nil {
		return
	}
	p.Attachments++
	b.last = fmt.Sprintf("Attached %s to #%d", filepath.Base(path), id)
}

func (b *board) openAdd(column string) {
	b.editorOpen = true
	b.editorHeading = "New task"
	b.editingID = 0
	b.editColumn = column
	b.draftTitle = ""
	b.draftDesc = ""
	b.draftTag = column
	b.draftPriority = "Medium"
}

func (b *board) openEdit(id int) {
	column, p := b.find(id)
	if p == nil {
		return
	}
	b.editorOpen = true
	b.editorHeading = "Edit task"
	b.editingID = id
	b.editColumn = column
	b.draftTitle = p.Title
	b.draftDesc = p.Desc
	b.draftTag = p.Tag
	b.draftPriority = p.Priority
}

func (b *board) saveEditor() {
	title := strings.TrimSpace(b.draftTitle)
	if title == "" {
		title = "Untitled"
	}
	priority := b.draftPriority
	if priority == "" {
		priority = "Medium"
	}
	tag := strings.TrimSpace(b.draftTag)
	if tag == "" {
		tag = b.editColumn
	}
	if b.editingID == 0 {
		p := kanbanCard{ID: b.next, Title: title, Desc: b.draftDesc, Tag: tag, Priority: priority}
		b.next++
		b.insert(b.editColumn, p, len(*b.column(b.editColumn)))
		b.last = fmt.Sprintf("Added #%d to %s", p.ID, b.editColumn)
	} else {
		if _, p := b.find(b.editingID); p != nil {
			p.Title = title
			p.Desc = b.draftDesc
			p.Tag = tag
			p.Priority = priority
			b.last = fmt.Sprintf("Edited #%d", b.editingID)
		}
	}
	b.editorOpen = false
}

func (b *board) move(column string, from, to int) {
	items := b.column(column)
	if from == to || from < 0 || from >= len(*items) {
		return
	}
	if to < 0 {
		to = 0
	}
	if to > len(*items)-1 {
		to = len(*items) - 1
	}
	p := (*items)[from]
	*items = append((*items)[:from], (*items)[from+1:]...)
	*items = append(*items, kanbanCard{})
	copy((*items)[to+1:], (*items)[to:])
	(*items)[to] = p
	b.last = fmt.Sprintf("Reordered %s", column)
}

func (b *board) drop(column string, data string, index int) {
	id := atoi(data)
	p, ok := b.remove(id)
	if !ok {
		return
	}
	p.Tag = column
	b.insert(column, p, index)
	b.last = fmt.Sprintf("Moved #%d to %s", id, column)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
