package main

import (
	"fmt"
	"os"

	"github.com/goi-gui/goi/ui"
)

func main() {
	app, err := ui.NewApp()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer app.Close()

	window, err := app.LoadWindow("ui/Main.goi")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	todoModel := &Todos{}

	err = window.Bind(func(w *ui.Window) error {
		todoStore := w.Store("Todo")

		todoStore.SetData("list", todoModel.List())

		todoStore.SetHandler("add", func() {
			todoModel.Add()
			todoStore.SetData("list", todoModel.List())
		})

		todoStore.SetHandler("edit", func(id int, text string) {
			todoModel.EditText(id, text)
			todoStore.SetData("list", todoModel.List())
		})

		todoStore.SetHandler("toggle", func(id int) {
			todoModel.Toggle(id)
			todoStore.SetData("list", todoModel.List())
		})

		todoStore.SetHandler("delete", func(id int) {
			todoModel.Delete(id)
			todoStore.SetData("list", todoModel.List())
		})

		todoStore.SetHandler("shuffle", func() {
			todoModel.Suffle()
			todoStore.SetData("list", todoModel.List())
		})

		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	err = app.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
