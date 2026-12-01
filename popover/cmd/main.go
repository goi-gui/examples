// Command popover shows the Popover component: three alignments, a panel that
// flips above the bottom edge instead of leaving the window, and a design that
// opens one panel through a store value and the Popover's show property.
//
// Run with: make popover (or cd popover && goi run)
package main

import (
	"fmt"
	"os"

	"github.com/goi-gui/goi/ui"
)

// open lives outside Bind on purpose: Bind runs again after every hot reload,
// so state declared inside it would reset on each save.
var open = "start"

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
		// The design shows the panel whose key matches this value; clicking the
		// anchor toggles it.
		if err := w.Store("App").SetHandler("onOpen", func(which string) {
			if open == which {
				open = ""
			} else {
				open = which
			}
			w.Store("App").SetData("open", open)
		}); err != nil {
			return err
		}
		w.Store("App").SetData("open", open)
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
