// Command kanban is the local test app for goi's drag and drop: reorder cards
// inside a column, move them between columns, edit them in a popup, and drop a
// desktop file on a card to attach it.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/goi-gui/goi/ui"
)

func main() {
	app, err := ui.NewApp()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer app.Close()

	win, err := app.LoadWindow("ui/Main.goi")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	b := newBoard()
	err = win.Bind(func(w *ui.Window) error {
		store := w.Store("Board")

		push := func() {
			store.SetData("backlog", b.backlog)
			store.SetData("ready", b.ready)
			store.SetData("doing", b.doing)
			store.SetData("done", b.done)
			store.SetData("last", b.last)
			store.SetData("editorOpen", b.editorOpen)
			store.SetData("editorHeading", b.editorHeading)
			store.SetData("draftTitle", b.draftTitle)
			store.SetData("draftDesc", b.draftDesc)
			store.SetData("draftTag", b.draftTag)
			store.SetData("draftPriority", b.draftPriority)
		}
		push()

		titleField := w.MustByID[*ui.TextField]("editorTitle")
		descField := w.MustByID[*ui.TextArea]("editorDesc")
		tagField := w.MustByID[*ui.TextField]("editorTag")

		if err := store.SetHandler("openAdd", func(column string) {
			b.openAdd(column)
			push()
			// A focused field keeps its local edit buffer, so the bound store
			// value alone does not clear it. Clear the nodes the popup is about
			// to show.
			titleField.Clear()
			descField.Clear()
			tagField.Clear()
			tagField.Text.Set(b.draftTag)
		}); err != nil {
			return err
		}
		if err := store.SetHandler("openEdit", func(id int) {
			b.openEdit(id)
			push()
			titleField.Clear()
			descField.Clear()
			tagField.Clear()
			titleField.Text.Set(b.draftTitle)
			descField.Text.Set(b.draftDesc)
			tagField.Text.Set(b.draftTag)
		}); err != nil {
			return err
		}
		if err := store.SetHandler("saveEditor", func() {
			b.saveEditor()
			push()
		}); err != nil {
			return err
		}
		if err := store.SetHandler("closeEditor", func() {
			b.editorOpen = false
			push()
		}); err != nil {
			return err
		}
		if err := store.SetHandler("setTitle", func(value string) {
			b.draftTitle = value
			store.SetData("draftTitle", value)
		}); err != nil {
			return err
		}
		if err := store.SetHandler("setDesc", func(value string) {
			b.draftDesc = value
			store.SetData("draftDesc", value)
		}); err != nil {
			return err
		}
		if err := store.SetHandler("setTag", func(value string) {
			b.draftTag = value
			store.SetData("draftTag", value)
		}); err != nil {
			return err
		}
		if err := store.SetHandler("setPriority", func(value string) {
			b.draftPriority = value
			store.SetData("draftPriority", value)
		}); err != nil {
			return err
		}

		if err := store.SetHandler("remove", func(id int) {
			if _, ok := b.remove(id); ok {
				b.last = fmt.Sprintf("Removed #%d", id)
				push()
			}
		}); err != nil {
			return err
		}
		if err := store.SetHandler("attach", func(id int, path string) {
			b.attach(id, path)
			push()
		}); err != nil {
			return err
		}
		if err := store.SetHandler("reset", func() {
			*b = *newBoard()
			push()
		}); err != nil {
			return err
		}

		moveIn := func(column string) func(from, to int) {
			return func(from, to int) {
				b.move(column, from, to)
				push()
			}
		}
		dropIn := func(column string) func(data string, index int) {
			return func(data string, index int) {
				b.drop(column, data, index)
				push()
			}
		}
		for _, name := range []string{"Backlog", "Ready", "Doing", "Done"} {
			column := strings.ToLower(name)
			if err := store.SetHandler("move"+name, moveIn(column)); err != nil {
				return err
			}
			if err := store.SetHandler("drop"+name, dropIn(column)); err != nil {
				return err
			}
		}

		w.OnKey(func(e ui.KeyEvent) {
			if e.Key == ui.KeyEscape && b.editorOpen {
				b.editorOpen = false
				push()
			}
		})
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
