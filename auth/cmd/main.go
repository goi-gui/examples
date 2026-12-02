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

	window.DefineTheme(ui.NewThemeFromSeed(ui.Opaque(0x014896), false))

	err = window.Bind(func(w *ui.Window) error {
		langStore := w.Store("Lang")

		langStore.SetData("selectedLang", "en")

		langStore.SetHandler("selectLang", func(lang string) {
			app.SetLanguage(lang)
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
