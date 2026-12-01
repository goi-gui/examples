package main

import (
	"fmt"

	"github.com/goi-gui/goi/ui"
)

func main() {
	app, err := ui.NewApp()
	if err != nil {
		panic(err)
	}

	win, err := app.LoadWindow("ui/Main.goi")
	if err != nil {
		panic(err)
	}

	win.Bind(func(w *ui.Window) error {
		w.Store("App").SetHandler("onSearch", func(term string) {
			fmt.Println("searching:", term)
		})
		w.Store("App").SetHandler("onSearchCurrent", func() {
			field, err := w.ByID[*ui.TextField]("searchTF")
			if err != nil {
				return
			}
			fmt.Println("searching:", field.Text.Get())
		})
		return nil
	})

	err = app.Run()
	if err != nil {
		panic(err)
	}
}
