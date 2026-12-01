// Command shopping is a product page: a rail of categories, a picture column
// and the product's details beside it.
//
// Run with: make shopping (or cd shopping && goi run)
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

	err = app.LoadVariableFont("Nunito", "fonts/Nunito-VariableFont_wght.ttf", nil)
	if err != nil {
		panic(err)
	}

	err = app.LoadVariableFont("Nunito", "fonts/Nunito-Italic-VariableFont_wght.ttf", nil)
	if err != nil {
		panic(err)
	}

	win, err := app.LoadWindow("ui/Main.goi")
	if err != nil {
		panic(err)
	}

	images := [][]string{
		{
			"goi://images/model1pink.jpg",
			"goi://images/model2pink.png",
			"goi://images/model3pink.png",
		},
		{
			"goi://images/model1blue.jpg",
			"goi://images/model2blue.png",
			"goi://images/model3blue.png",
		},
		{
			"goi://images/model1purple.jpg",
			"goi://images/model2purple.png",
			"goi://images/model3purple.jpg",
		},
	}
	selectedImageIndex := 0

	isReviewsExpanded := true
	selectedSize := 6
	colors := []uint32{0xeac5c9ff, 0x7babe7ff, 0x432a80ff}
	selectedColorIndex := 0
	isFavourite := false

	setTheme := func(c uint32) {
		win.DefineTheme(ui.NewThemeFromSeed(c, false))
		win.DefineTheme(ui.NewThemeFromSeed(c, true))
	}

	setTheme(colors[selectedColorIndex])

	err = win.Bind(func(w *ui.Window) error {
		w.Store("App").SetHandler("fetchUser", func() {
		})
		w.Store("App").SetData("image1Path", images[selectedColorIndex][0])
		w.Store("App").SetData("image2Path", images[selectedColorIndex][1])
		w.Store("App").SetData("image3Path", images[selectedColorIndex][2])
		w.Store("App").SetData("selectedImageIndex", selectedImageIndex)
		w.Store("App").SetData("isReviewsExpanded", isReviewsExpanded)
		w.Store("App").SetData("selectedSize", selectedSize)
		w.Store("App").SetData("colors", colors)
		w.Store("App").SetData("selectedColorIndex", selectedColorIndex)
		w.Store("App").SetData("isFavourite", isFavourite)

		w.Store("App").SetHandler("onToggleReviews", func() {
			isReviewsExpanded = !isReviewsExpanded
			w.Store("App").SetData("isReviewsExpanded", isReviewsExpanded)
		})

		w.Store("App").SetHandler("onToggleFavourite", func() {
			isFavourite = !isFavourite
			w.Store("App").SetData("isFavourite", isFavourite)
		})

		w.Store("App").SetHandler("onSelectColor", func(index int) {
			selectedColorIndex = index
			setTheme(colors[selectedColorIndex])
			w.Store("App").SetData("selectedColorIndex", selectedColorIndex)
			w.Store("App").SetData("image1Path", images[selectedColorIndex][0])
			w.Store("App").SetData("image2Path", images[selectedColorIndex][1])
			w.Store("App").SetData("image3Path", images[selectedColorIndex][2])
		})

		w.Store("App").SetHandler("onSelectSize", func(size int) {
			selectedSize = size
			w.Store("App").SetData("selectedSize", selectedSize)
		})

		w.Store("App").SetHandler("onSelectImage", func(index int) {
			selectedImageIndex = index
			w.Store("App").SetData("selectedImageIndex", selectedImageIndex)
		})
		return nil
	})
	if err != nil {
		panic(err)
	}

	err = app.Run()
	if err != nil {
		panic(err)
	}
}
