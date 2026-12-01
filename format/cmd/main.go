// Command format shows the formatf builtin and a store starting at zero.
//
// The design starts with the values its store declares; the button below writes
// a new count from Go, and every interpolated text follows it.
// Run with: make format (or cd format && goi run)
package main

import (
	"fmt"
	"os"

	"github.com/goi-gui/goi/ui"
)

// count lives outside Bind: Bind runs again after a hot reload, so the state
// must survive it.
var count = 3

func main() {
	app, err := ui.NewApp()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	win, err := app.LoadWindow("ui/Main.goi")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	err = win.Bind(func(w *ui.Window) error {
		// The store starts at zero; the design already draws.
		w.Store("App").SetData("count", count)
		w.MustByID[*ui.Button]("more").OnClick(func(ui.ClickEvent) {
			count++
			w.Store("App").SetData("count", count)
			w.Store("App").SetData("discount", count >= 5)
			w.Store("App").SetData("label", "Items")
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
