// Command gallery renders every Material 3 Expressive component in one window,
// one category page at a time.
// It is the visual reference for the component set and doubles as a manual
// test: click, type, drag and scroll.
//
// Run with: make gallery (or cd gallery && goi run)
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/goi-gui/goi/ui"
)

// page is one category: the panel it shows and the label used in the app bar and
// the navigation surfaces.
type page struct {
	id    string
	label string
}

var pages = []page{
	{"pageButtons", "Buttons"},
	{"pageInputs", "Inputs"},
	{"pageSurfaces", "Surfaces"},
	{"pageFeedback", "Feedback"},
	{"pageLayout", "Layout"},
	{"pageMotion", "Motion"},
	{"pageTable", "Table"},
	{"pageTypography", "Typography"},
	{"pageMarkdown", "Markdown"},
	{"pageMermaid", "Mermaid"},
	{"pageMedia", "Media"},
	{"pageCharts", "Charts"},
}

// drawerIDs are the drawer items, one per page and in the same order, so
// selection and the click handler cannot list a page twice or miss one.
var drawerIDs = []string{
	"drawerButtons", "drawerInputs", "drawerSurfaces", "drawerFeedback",
	"drawerLayout", "drawerMotion", "drawerTable", "drawerTypography",
	"drawerMarkdown", "drawerMermaid", "drawerMedia", "drawerCharts",
}

// navIDs are the containers that own a destination selection: the rail and the
// bottom bar. The drawer items are wired one by one below, because they also
// close the drawer.
var navIDs = []string{"rail", "navbar"}

// galleryRow is one row of the gallery's for-loop demo.
type galleryRow struct {
	Title      string `goi:"title"`
	Supporting string `goi:"supporting"`
}

// person is one row of the Table page, filled through the Table store.
type person struct {
	Name string `goi:"name"`
	Role string `goi:"role"`
	Team string `goi:"team"`
	Age  int    `goi:"age"`
}

// dragCard is one card of the Motion page's drag and drop demo.
type dragCard struct {
	ID    int    `goi:"id"`
	Label string `goi:"label"`
}

var dragLeft = []dragCard{
	{ID: 1, Label: "Design"},
	{ID: 2, Label: "Build"},
	{ID: 3, Label: "Ship"},
}
var dragRight = []dragCard{{ID: 4, Label: "Review"}}

// people lives outside Bind: Bind runs again after a hot reload, so the rows are
// app state and Bind only re-applies them.
var people = []person{
	{Name: "Kaan", Role: "Framework author", Team: "Core", Age: 31},
	{Name: "Ada", Role: "Mathematician", Team: "Research", Age: 36},
	{Name: "Linus", Role: "Kernel maintainer", Team: "Core", Age: 54},
	{Name: "Grace", Role: "Compiler engineer", Team: "Tooling", Age: 45},
	{Name: "Alan", Role: "Designer", Team: "Product", Age: 28},
	{Name: "Margaret", Role: "Flight software", Team: "Research", Age: 41},
	{Name: "Dennis", Role: "Systems programmer", Team: "Tooling", Age: 39},
	{Name: "Barbara", Role: "Language designer", Team: "Research", Age: 47},
	{Name: "Ken", Role: "Systems programmer", Team: "Core", Age: 52},
	{Name: "Radia", Role: "Network engineer", Team: "Product", Age: 33},
}

func moveDragCards(items []dragCard, from, to int) []dragCard {
	if from == to || from < 0 || from >= len(items) {
		return items
	}
	if to < 0 {
		to = 0
	}
	if to > len(items)-1 {
		to = len(items) - 1
	}
	card := items[from]
	items = append(items[:from], items[from+1:]...)
	items = append(items, dragCard{})
	copy(items[to+1:], items[to:])
	items[to] = card
	return items
}

func insertDragCard(items []dragCard, card dragCard, index int) []dragCard {
	if index < 0 || index > len(items) {
		index = len(items)
	}
	items = append(items, dragCard{})
	copy(items[index+1:], items[index:])
	items[index] = card
	return items
}

func removeDragCard(id int) (dragCard, bool) {
	for _, list := range []*[]dragCard{&dragLeft, &dragRight} {
		for i, card := range *list {
			if card.ID != id {
				continue
			}
			*list = append((*list)[:i], (*list)[i+1:]...)
			return card, true
		}
	}
	return dragCard{}, false
}

func main() {
	app, err := ui.NewApp()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// Without Parse, flag.Arg never sees the path: the gallery would always open
	// its own design and ignore the argument.
	flag.Parse()
	path := "ui/Main.goi"
	if arg := flag.Arg(0); arg != "" {
		path = arg
	}
	win, err := app.LoadWindow(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	app.ShowFPS(true)
	app.VSync(false)
	app.MaxFPS(120)

	// Which page is open is app state: a reload rebuilds the nodes, not the state.
	active := 0
	drawerOpen := false
	dark := false
	// Whether the shared-element tile is at the large size, kept outside Bind
	// so a hot reload lands on the same page state.
	heroBig := false
	// Until someone uses a theme switch, `theme: app.systemMode` owns the
	// scheme. The first switch takes it over, and a reload keeps that choice.
	themeChosen := false

	if err := win.Bind(func(w *ui.Window) error {
		// An image that exists only in Go: SetImage takes any image.Image, so a
		// chart or a screenshot needs no file and no src.
		if gen, err := w.ByID[*ui.Image]("generated"); err == nil {
			gen.SetImage(gradient(180, 120))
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
			if bar, err := w.ByID[*ui.TopAppBar]("appbar"); err == nil {
				bar.Label.Set(pages[i].label)
			}
			// Every nav surface shows the same selection, whichever one was used.
			for _, id := range navIDs {
				if h, _ := w.ByID[*ui.NavigationRail](id); h != nil {
					selectChildren(h.Base(), i)
				}
				if h, _ := w.ByID[*ui.NavigationBar](id); h != nil {
					selectChildren(h.Base(), i)
				}
			}
			for j, id := range drawerIDs {
				if item, err := w.ByID[*ui.NavigationItem](id); err == nil {
					item.M3().Selected.Set(j == i)
				}
			}
		}

		// The drawer slides in from the left edge and back out to it. translateX
		// is the animation (left reserves -1 for "auto") and visibility only
		// flips at the ends, so a half-open sheet keeps drawing; a second press
		// mid-slide continues from where it is instead of jumping.
		const drawerW = 320
		var drawerStop *ui.Tween
		slideDrawer := func(frame *ui.Positioned, to float64, visibleAfter bool, done func()) {
			if drawerStop != nil {
				drawerStop.Stop()
				drawerStop = nil
			}
			from := frame.TranslateX.Get()
			if from == to {
				frame.SetVisible(visibleAfter)
				if done != nil {
					done()
				}
				return
			}
			ease := ui.Emphasized
			if to > from {
				ease = ui.Standard
			}
			drawerStop = app.Tween(250*time.Millisecond, ease, func(p float64) {
				frame.TranslateX.Set(from + (to-from)*p)
				if p >= 1 {
					frame.SetVisible(visibleAfter)
					if done != nil {
						done()
					}
				}
			})
		}
		setDrawer := func(open bool) {
			drawerOpen = open
			scrim, _ := w.ByID[*ui.Rectangle]("scrim")
			frame, err := w.ByID[*ui.Positioned]("drawerFrame")
			if err != nil {
				return
			}
			if open {
				if !frame.Base().Visible() {
					frame.TranslateX.Set(-drawerW)
					frame.SetVisible(true)
				}
				if scrim != nil {
					scrim.SetVisible(true)
				}
				slideDrawer(frame, 0, true, nil)
				return
			}
			if !frame.Base().Visible() {
				return
			}
			// The scrim stays for the slide out, then goes with the sheet.
			slideDrawer(frame, -drawerW, false, func() {
				if scrim != nil {
					scrim.SetVisible(false)
				}
			})
		}

		// Both theme controls drive this one function: the rail switch and the
		// one on the Layout page stay in step because neither owns the state.
		applyTheme := func(d bool) {
			themeChosen = true
			dark = d
			theme := "light"
			if d {
				theme = "dark"
			}
			w.Root().Theme.Set(theme)
			for _, id := range []string{"darkSwitch", "railTheme", "drawerTheme"} {
				if sw, err := w.ByID[*ui.Switch](id); err == nil {
					sw.Checked.Set(d)
				}
			}
		}

		// Seed the Terminal page's demo screen; Clear keeps a hot reload from
		// appending it a second time.
		if term, err := w.ByID[*ui.Terminal]("galleryTerminal"); err == nil {
			term.Clear()
			term.FeedString("\x1b[1;32mgoi gallery\x1b[0m\r\n$ goi run\r\n\x1b[38;5;75mready\x1b[0m - edit a .goi file to reload\r\n")
		}

		// The command palette opens from its button or Mod+K; its commands
		// reuse the same navigation and theme handlers as the visible controls.
		if palette, err := w.ByID[*ui.CommandPalette]("palette"); err == nil {
			showPage := func(id string) {
				for i, p := range pages {
					if p.id == id {
						show(i)
						return
					}
				}
			}
			palette.SetCommands(
				ui.Command{
					ID:       "theme",
					Label:    "Toggle dark mode",
					Detail:   "Switch the gallery theme",
					Icon:     "dark_mode",
					Keywords: "light dark scheme",
					Run:      func() { applyTheme(!dark) },
				},
				ui.Command{
					ID:       "charts",
					Label:    "Go to Charts",
					Detail:   "Open the chart components",
					Icon:     "bar_chart",
					Keywords: "graphs data",
					Run:      func() { showPage("pageCharts") },
				},
				ui.Command{
					ID:       "layout",
					Label:    "Go to Layout",
					Detail:   "Open layout and navigation components",
					Icon:     "dashboard",
					Keywords: "pagination stepper timeline",
					Run:      func() { showPage("pageLayout") },
				},
			)
			if b, err := w.ByID[*ui.Button]("openPalette"); err == nil {
				b.OnClick(func(ui.ClickEvent) { palette.Toggle() })
			}
			if err := w.BindShortcut("Mod+K", palette.Toggle); err != nil {
				return err
			}
		}

		if banner, err := w.ByID[*ui.Banner]("galleryBanner"); err == nil {
			banner.OnAction(func(action string) { fmt.Println("banner:", action) })
		}

		// Restore the state a reload must not lose. A still-unset theme is left
		// to `app.systemMode`, so the switch starts on whatever the desktop uses.
		show(active)
		setDrawer(drawerOpen)
		if themeChosen {
			applyTheme(dark)
		}

		// Gestures: the card follows a pan and goes home on a double tap or a
		// long press. The offset lives in the node, so a reload keeps it.
		if box, err := w.ByID[*ui.Positioned]("dragBox"); err == nil {
			if knob, err := w.ByID[*ui.GestureDetector]("dragKnob"); err == nil {
				var x float64
				knob.OnPanStart(func(ui.PanEvent) { x = box.TranslateX.Get() })
				knob.OnPanUpdate(func(e ui.PanEvent) {
					x += e.DX
					box.TranslateX.Set(x)
				})
				knob.OnDoubleTap(func(ui.ClickEvent) { box.TranslateX.Set(0) })
				knob.OnLongPress(func(ui.ClickEvent) { box.TranslateX.Set(0) })
				if label, err := w.ByID[*ui.Text]("dragState"); err == nil {
					knob.OnPanStart(func(ui.PanEvent) { label.Text.Set("Dragging") })
					knob.OnPanEnd(func(ui.PanEvent) { label.Text.Set("Drag me") })
				}
			}
		}

		// Navigation: a click on a destination reports its index.
		if rail, err := w.ByID[*ui.NavigationRail]("rail"); err == nil {
			rail.OnSelect(show)
		}
		if bar, err := w.ByID[*ui.NavigationBar]("navbar"); err == nil {
			bar.OnSelect(show)
		}
		for j, id := range drawerIDs {
			idx := j
			if item, err := w.ByID[*ui.NavigationItem](id); err == nil {
				item.OnClick(func(ui.ClickEvent) {
					show(idx)
					setDrawer(false)
				})
			}
		}

		// The app-bar leading icon opens the drawer. Its hit area is measured from
		// the bar's own edge, because a rail beside it moves the bar's left edge
		// off the window's.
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
		if scrim, err := w.ByID[*ui.Rectangle]("scrim"); err == nil {
			scrim.OnClick(func(ui.ClickEvent) { setDrawer(false) })
		}
		w.OnKey(func(e ui.KeyEvent) {
			if e.Key == ui.KeyEscape {
				setDrawer(false)
			}
		})

		// The data demo: the design's for loop builds one row per item, so
		// Bind only supplies the slice.
		w.Store("Layout").SetData("rows", []galleryRow{
			{Title: "VPN will not connect", Supporting: "Ada"},
			{Title: "Printer queue is stuck", Supporting: "Grace"},
		})

		// The Table page: the same rows, and the Go side of sorting and
		// selection. SortBy takes the column key the design declared, so no
		// index is repeated in Go.
		w.Store("Table").SetData("people", people)
		// The Charts page reads these from a list item, which is what lets a
		// design take one number from Go and keep the rest in the file.
		w.Store("Charts").SetData("uptime", 99.4)
		w.Store("Charts").SetData("direct", 42.0)

		// The Motion page's drag and drop demo: the two lists are Go state, and
		// the handlers move the cards before rebuilding the rows.
		motion := w.Store("Motion")
		pushDrag := func() {
			motion.SetData("left", dragLeft)
			motion.SetData("right", dragRight)
		}
		pushDrag()
		if err := motion.SetHandler("moveLeft", func(from, to int) {
			dragLeft = moveDragCards(dragLeft, from, to)
			pushDrag()
		}); err != nil {
			return err
		}
		if err := motion.SetHandler("moveRight", func(from, to int) {
			dragRight = moveDragCards(dragRight, from, to)
			pushDrag()
		}); err != nil {
			return err
		}
		dropDrag := func(right bool) func(data string, index int) {
			return func(data string, index int) {
				id, err := strconv.Atoi(data)
				if err != nil {
					return
				}
				card, ok := removeDragCard(id)
				if !ok {
					return
				}
				if right {
					dragRight = insertDragCard(dragRight, card, index)
				} else {
					dragLeft = insertDragCard(dragLeft, card, index)
				}
				pushDrag()
			}
		}
		if err := motion.SetHandler("dropLeft", dropDrag(false)); err != nil {
			return err
		}
		if err := motion.SetHandler("dropRight", dropDrag(true)); err != nil {
			return err
		}

		w.SetCustomColor("accent", 0xC62828FF)
		if table, err := w.ByID[*ui.Table]("tablePeople"); err == nil {
			showSorted := func(key string, ascending bool, cleared bool) {
				t, err := w.ByID[*ui.Text]("tableSorted")
				if err != nil {
					return
				}
				if cleared {
					t.Text.Set("declaration order")
					return
				}
				dir := "ascending"
				if !ascending {
					dir = "descending"
				}
				t.Text.Set(fmt.Sprintf("sorted by %q, %s", key, dir))
			}
			showSelection := func() {
				t, err := w.ByID[*ui.Text]("tableSelected")
				if err != nil {
					return
				}
				rows := table.SelectedRows()
				if len(rows) == 0 {
					t.Text.Set("no row selected")
					return
				}
				names := make([]string, 0, len(rows))
				for _, i := range rows {
					names = append(names, table.CellValue(i, 0))
				}
				t.Text.Set(fmt.Sprintf("selected %d: %s", len(rows), strings.Join(names, ", ")))
			}
			table.OnSort(func(s ui.SortOrder) { showSorted(s.Key, s.Ascending, false) })
			table.OnSelect(func(int) { showSelection() })

			if b, err := w.ByID[*ui.Button]("tableSortName"); err == nil {
				b.OnClick(func(ui.ClickEvent) {
					if table.SortBy("name", true) {
						showSorted("name", true, false)
					}
				})
			}
			if b, err := w.ByID[*ui.Button]("tableSortAge"); err == nil {
				b.OnClick(func(ui.ClickEvent) {
					if table.SortBy("age", false) {
						showSorted("age", false, false)
					}
				})
			}
			if b, err := w.ByID[*ui.Button]("tableClearSort"); err == nil {
				b.OnClick(func(ui.ClickEvent) {
					table.SortColumn.Set(-1)
					showSorted("", true, true)
				})
			}
			if b, err := w.ByID[*ui.Button]("tableSelectFirstTwo"); err == nil {
				b.OnClick(func(ui.ClickEvent) {
					table.SetSelectedRows(0, 1)
					showSelection()
				})
			}
		}
		// The Motion page: the three dots travel the same distance and differ
		// only in easing. Stops are kept so a second Play cancels the first run
		// instead of leaving two tweens pulling the same Left property.
		var easingStops []*ui.Tween
		playEasing := func() {
			for _, stop := range easingStops {
				stop.Stop()
			}
			easingStops = easingStops[:0]
			for _, d := range []struct {
				id   string
				ease ui.Easing
			}{
				{"dotLinear", ui.Linear},
				{"dotStandard", ui.Standard},
				{"dotEmphasized", ui.Emphasized},
			} {
				dot, err := w.ByID[*ui.Positioned](d.id)
				if err != nil {
					continue
				}
				dot.Left.Set(0)
				easingStops = append(easingStops, app.Animate(&dot.Left, 264, 700*time.Millisecond, d.ease))
			}
		}
		if b, err := w.ByID[*ui.Button]("playEasing"); err == nil {
			b.OnClick(func(ui.ClickEvent) { playEasing() })
		}

		// One value drives the slider and the progress ring, so the Motion page
		// shows that any numeric Prop can be animated.
		valueUp := false
		if b, err := w.ByID[*ui.Button]("playValue"); err == nil {
			b.OnClick(func(ui.ClickEvent) {
				valueUp = !valueUp
				to := 0.9
				if !valueUp {
					to = 0.15
				}
				if sl, err := w.ByID[*ui.Slider]("motionSlider"); err == nil {
					app.Animate(&sl.Value, to, 700*time.Millisecond, ui.Standard)
				}
				if pg, err := w.ByID[*ui.CircularProgress]("motionProgress"); err == nil {
					app.Animate(&pg.Value, to, 900*time.Millisecond, ui.Emphasized)
				}
			})
		}

		// Shared element: two Heroes carry the same tag, and flipping which one
		// paints makes the picture fly from the small box into the large one.
		if small, err := w.ByID[*ui.Hero]("heroSmall"); err == nil {
			if big, err := w.ByID[*ui.Hero]("heroBig"); err == nil {
				apply := func() {
					small.SetVisible(!heroBig)
					big.SetVisible(heroBig)
				}
				apply()
				if b, err := w.ByID[*ui.Button]("heroToggle"); err == nil {
					b.OnClick(func(ui.ClickEvent) {
						heroBig = !heroBig
						apply()
					})
				}
			}
		}

		// The rail switch and the one on the Layout page are both entry points to
		// the theme.
		for _, id := range []string{"railTheme", "darkSwitch", "drawerTheme"} {
			if sw, err := w.ByID[*ui.Switch](id); err == nil {
				sw.OnToggle(applyTheme)
			}
		}

		// The animated Image and SVG demo: one switch drives all three clocks.
		if sw, err := w.ByID[*ui.Switch]("animPause"); err == nil {
			sw.OnToggle(func(paused bool) {
				for _, id := range []string{"gifImage", "apngImage"} {
					if im, err := w.ByID[*ui.Image](id); err == nil {
						im.Paused.Set(paused)
					}
				}
				if s, err := w.ByID[*ui.SVG]("spinSVG"); err == nil {
					s.Paused.Set(paused)
				}
			})
		}

		// loop: false plays one pass and holds the last frame; the switch flips
		// the same property on every clip.
		if sw, err := w.ByID[*ui.Switch]("animLoop"); err == nil {
			sw.OnToggle(func(loop bool) {
				for _, id := range []string{"gifImage", "apngImage"} {
					if im, err := w.ByID[*ui.Image](id); err == nil {
						im.Loop.Set(loop)
					}
				}
				if s, err := w.ByID[*ui.SVG]("spinSVG"); err == nil {
					s.Loop.Set(loop)
				}
			})
		}

		// Wire the stateful controls so the pages behave, not just draw.
		if sw, err := w.ByID[*ui.Switch]("switchOn"); err == nil {
			sw.OnToggle(func(v bool) { fmt.Println("switch:", v) })
		}
		// The FAB menu opens and closes: a closed menu gives its actions no bounds,
		// so they neither draw nor take a click.
		if fab, err := w.ByID[*ui.FABMenu]("fabMenu"); err == nil {
			fab.OnClick(func(ui.ClickEvent) {
				fab.Expanded.Set(!fab.Expanded.Get())
			})
		}
		if cb, err := w.ByID[*ui.Checkbox]("check"); err == nil {
			cb.OnToggle(func(v bool) { fmt.Println("checkbox:", v) })
		}
		if sl, err := w.ByID[*ui.Slider]("slider"); err == nil {
			sl.OnChangeValue(func(v float64) { fmt.Printf("slider: %.2f\n", v) })
		}
		if f, err := w.ByID[*ui.TextField]("field"); err == nil {
			f.OnEdit(func(s string) { fmt.Println("field:", s) })
		}
		// The pickers own their value; a click on a cell or the dial sets it and
		// reports it, so the caption below shows what was picked.
		if dp, err := w.ByID[*ui.DatePicker]("datePicker"); err == nil {
			dp.OnSubmit(func(v string) {
				if t, err := w.ByID[*ui.Text]("dateValue"); err == nil {
					t.Text.Set("Picked " + v)
				}
			})
		}
		picked := func(v string) {
			if t, err := w.ByID[*ui.Text]("timeValue"); err == nil {
				t.Text.Set("Picked " + v)
			}
		}
		for _, id := range []string{"timePicker", "timeInput"} {
			if tp, err := w.ByID[*ui.TimePicker](id); err == nil {
				tp.OnSubmit(picked)
			}
		}
		if cp, err := w.ByID[*ui.ColorPicker]("colorPicker"); err == nil {
			picked := func(v string) {
				if t, err := w.ByID[*ui.Text]("colorValue"); err == nil {
					t.Text.Set("Picked " + v)
				}
			}
			cp.OnSubmit(picked)
			cp.OnOK(picked)
			cp.OnCancel(func(v string) {
				if t, err := w.ByID[*ui.Text]("colorValue"); err == nil {
					t.Text.Set("Cancelled " + v)
				}
			})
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

// selectChildren marks destination i as selected. Only NavigationItems count as
// destinations, so the rail's theme switch below them does not shift the index.
func selectChildren(b *ui.NodeBase, i int) {
	n := 0
	for _, kid := range b.Children() {
		if kid.Kind() != "NavigationItem" {
			continue
		}
		c, ok := kid.(interface{ M3() *ui.Component })
		if !ok {
			continue
		}
		if m := c.M3(); m != nil {
			m.Selected.Set(n == i)
		}
		n++
	}
}

// gradient is the in-memory picture the gallery hands to Image.SetImage.
func gradient(w, h int) image.Image {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.Set(x, y, color.RGBA{
				R: uint8(0x67 + x*80/w),
				G: uint8(0x50 + y*90/h),
				B: uint8(0xA4 - x*40/w),
				A: 0xFF,
			})
		}
	}
	return m
}
