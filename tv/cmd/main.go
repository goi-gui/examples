// Command tv shows a live television player: the channel list is store data
// filled from Go, and picking a row sets the URL the Video plays.
//
// Run with: make tv (or cd tv && goi run)
//
// The channels are public HLS streams and need network access.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/goi-gui/goi/ui"
)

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

	isChannelListOpen := true

	err = win.Bind(func(w *ui.Window) error {
		w.Store("App").SetData("channels", channels)
		w.Store("App").SetData("selectedChannelIndex", -1)
		w.Store("App").SetData("selectedChannelURL", "")
		w.Store("App").SetHandler("onChannelPick", func(index int) {
			selectedChannel := channels[index]
			w.Store("App").SetData("selectedChannelIndex", index)
			w.Store("App").SetData("selectedChannelName", selectedChannel.Name)
			w.Store("App").SetData("selectedChannelURL", selectedChannel.URL)
		})

		channelListBG := w.MustByID[*ui.Column]("channelListBG")

		w.Store("App").SetHandler("toggleChannelList", func() {
			if isChannelListOpen {
				isChannelListOpen = !isChannelListOpen
				app.Tween(200*time.Millisecond, ui.Standard, func(f float64) {
					channelListBG.SetWidth(400 - (f * 400))
				})
				return
			}
			isChannelListOpen = !isChannelListOpen
			app.Tween(200*time.Millisecond, ui.Standard, func(f float64) {
				channelListBG.SetWidth(f * 400)
			})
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
