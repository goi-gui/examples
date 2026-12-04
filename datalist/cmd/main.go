// Command datalist shows a list a design draws from data the app holds.
//
// The design declares its values and handlers in a `store` block; Go fills the
// values with Store.SetData and the handlers with Store.SetHandler.
// Run with: make datalist (or cd datalist && goi run)
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/goi-gui/goi/ui"
)

type ticket struct {
	Title     string `goi:"title"`
	Requester string `goi:"requester"`
	Unread    bool   `goi:"unread"`
}

// tickets lives outside Bind: Bind runs again after a hot reload, so the list
// the app holds is state, and Bind only re-applies it.
var tickets = []ticket{
	{Title: "VPN will not connect", Requester: "Ada", Unread: true},
	{Title: "Printer queue is stuck", Requester: "Grace", Unread: false},
	{Title: "Screen flickers on resume", Requester: "Alan", Unread: true},
}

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

	// fetch stands in for an API call. It loads for a moment, then sets the
	// list; the design rebuilds its rows by itself.
	fetch := func() {
		win.Store("App").SetData("loading", true)
		go func() {
			time.Sleep(1 * time.Second)
			// The tree belongs to the UI goroutine, so the result is posted.
			app.Post(func() {
				win.Store("App").SetData("loading", false)
				win.Store("App").SetData("tickets", tickets)
				win.Store("App").SetData("count", len(tickets))
			})
		}()
	}

	err = win.Bind(func(w *ui.Window) error {
		if err := w.Store("App").SetHandler("onReload", fetch); err != nil {
			return err
		}
		if err := w.Store("App").SetHandler("onOpen", func(title string) {
			fmt.Println("open:", title)
		}); err != nil {
			return err
		}
		// Bind runs again on every reload; re-applying is cheap and idempotent.
		w.Store("App").SetData("loading", false)
		w.Store("App").SetData("tickets", tickets)
		w.Store("App").SetData("count", len(tickets))
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fetch()
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
