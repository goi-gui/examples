// Command storybook shows every goi component on its own page: the variants
// it has, the states it can be in, and the ways a design uses it.
//
// The page table in pages.go drives the sidebar and the pages, so adding a page
// is one entry there and one design file under assets/ui/pages.
//
// Run with: make storybook (or cd storybook && goi run)
package main

import (
	"fmt"
	"os"

	"github.com/goi-gui/goi/ui"
)

// navRow is one sidebar row: a page, its group (written once at the group's
// first row) and whether it is the page on screen.
type navRow struct {
	ID     string `goi:"id"`
	Label  string `goi:"label"`
	Group  string `goi:"group"`
	Active bool   `goi:"active"`
}

// navRows builds the rows the two sidebars draw, with the group name only on
// the first page of each group.
func navRows(active int) []navRow {
	rows := make([]navRow, len(pages))
	last := ""
	for i, p := range pages {
		group := ""
		if p.group != last {
			group, last = p.group, p.group
		}
		rows[i] = navRow{ID: p.id, Label: p.label, Group: group, Active: i == active}
	}
	return rows
}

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

	// The open page, the drawer and the scheme outlive Bind: a hot reload
	// rebuilds the nodes, not the state.
	active := 0
	drawerOpen := false
	dark := false
	themeChosen := false

	if err := win.Bind(func(w *ui.Window) error {
		shell := w.Store("Shell")

		setDrawer := func(open bool) {
			drawerOpen = open
			if frame, err := w.ByID[*ui.Positioned]("navFrame"); err == nil {
				frame.SetVisible(open)
			}
			if scrim, err := w.ByID[*ui.Rectangle]("scrim"); err == nil {
				scrim.SetVisible(open)
			}
		}

		show := func(i int) {
			if i < 0 || i >= len(pages) {
				return
			}
			active = i
			for j, p := range pages {
				if n, err := w.ByID[*ui.Column](p.id); err == nil {
					n.SetVisible(j == i)
				}
			}
			shell.SetData("title", pages[i].label)
			shell.SetData("rows", navRows(i))
		}

		if err := shell.SetHandler("onSelect", func(id string) {
			for i, p := range pages {
				if p.id == id {
					show(i)
					setDrawer(false)
					return
				}
			}
		}); err != nil {
			return err
		}

		// The compact bar's leading icon opens the drawer. TopAppBar reports a
		// click, not a per-icon one, so the leading 56dp is the icon's box.
		if bar, err := w.ByID[*ui.TopAppBar]("appbar"); err == nil {
			bar.OnClick(func(e ui.ClickEvent) {
				local := e.X
				for n := ui.Node(bar); n != nil; n = n.Base().Parent() {
					local -= n.Base().Bounds().X
				}
				if local <= 56 && bar.Icon.Get() != "" {
					setDrawer(!drawerOpen)
				}
			})
		}

		applyTheme := func(d bool) {
			themeChosen = true
			dark = d
			name := "light"
			if d {
				name = "dark"
			}
			w.Root().Theme.Set(name)
			for _, id := range []string{"sidebarTheme", "drawerTheme"} {
				if sw, err := w.ByID[*ui.Switch](id); err == nil {
					sw.Checked.Set(d)
				}
			}
		}
		for _, id := range []string{"sidebarTheme", "drawerTheme"} {
			if sw, err := w.ByID[*ui.Switch](id); err == nil {
				sw.OnToggle(applyTheme)
			}
		}

		// Restore what a reload must keep. A still-unset theme follows
		// app.systemMode as the design asks.
		show(active)
		setDrawer(drawerOpen)
		if themeChosen {
			applyTheme(dark)
		}
		return nil
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
