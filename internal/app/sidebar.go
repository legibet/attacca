package app

import (
	"log"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const sidebarGap = space1 / 2

// sidebar builds the column along the window's left edge, width DIPs
// wide: Search, the browse entries under it, and the current cover at its
// bottom when it stands there. It runs up under the window buttons and
// moves the window there.
func (a *App) sidebar(width *ui.Memo[float32]) {
	const top, side = topBarHeight + space1, space3
	col := ui.Column()
	// The cover takes the room under the rows, which never move: the rows,
	// the gaps between them and the gaps around it. It is no taller than
	// sidebarCoverMaxAspect times its width.
	coverBox := func() ui.Size {
		n := float32(len(sections))
		rows := (n+1)*controlHeight + searchRowGap + (n+1)*sidebarGap + sidebarCoverGap
		w := width.Get() - 2*side
		return ui.Size{Width: w, Height: max(0, min(col.Size().Get().Height-top-side-rows, w*sidebarCoverMaxAspect))}
	}
	col.Style(s.Width(width), s.NoShrink(true), s.Background(chrome),
		s.Padding(top, side, side, side), s.Gap(sidebarGap)).
		DragWindow().
		Draw(rule(edgeRight)).
		Children(func() {
			a.searchRow().Style(s.MarginBottom(searchRowGap - sidebarGap))
			for _, sec := range sections {
				a.sidebarEntry(sec)
			}
			a.sidebarCover(coverBox)
		})
}

var (
	sidebarRowLook = s.Of(s.Height(controlHeight), s.PaddingX(space2), s.Gap(space2), s.Justify(s.Start), plate)
	sidebarIconOn  = s.TextColor(textPrimary)
)

// sidebarRow is a row of the sidebar: its icon and its title, on while on
// reports true, which only a destination does.
func sidebarRow(svg *ui.SVG, title string, on func() bool, trailing func()) ui.Element {
	b := ui.ButtonBase().Label(title).Style(sidebarRowLook)
	icon := s.TextColor(textSecondary)
	if on != nil {
		b.Style(s.When(on, onPlate))
		icon = s.Of(icon, s.When(on, sidebarIconOn))
		ui.Watch(on, func(on, _ bool) {
			if on {
				b.Current(ui.CurrentPage)
			} else {
				b.Current(ui.CurrentNone)
			}
		})
	}
	return b.Children(func() {
		iconOf(svg, iconSize).Style(icon)
		typeBody.text(title).Style(s.TextColor(textPrimary), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(0))
		if trailing != nil {
			trailing()
		}
	})
}

// searchRow opens the command palette. It is an action, not a
// destination: never on, it shows its key at its right edge.
func (a *App) searchRow() ui.Element {
	return sidebarRow(iconSearch, "Search", nil, func() {
		typeCaption.text(keyText("K")).Style(s.TextColor(textTertiary), s.NoShrink(true))
	}).KeyShortcuts(ui.Cmd, ui.KeyK).OnClick(a.openPalette)
}

// sidebarEntry is a section's row. From a page inside the section, as an
// album, it goes to the section's own page. A click, also on the section
// shown, checks whether the server has scanned its library since it
// downloaded (checkLibrary).
func (a *App) sidebarEntry(sec section) {
	sidebarRow(sec.icon, sec.title, func() bool { return a.section.Get() == sec }, nil).OnClick(func() {
		a.nav.Push(sec.path)
		a.checkLibrary()
	})
}

// fitSidebar returns the sidebar's width w within its limits, in a window
// winW wide.
func fitSidebar(w, winW float32) float32 {
	return max(sidebarMinWidth, min(w, sidebarMaxWidth, winW-pageMinWidth))
}

// sidebarEdge is the sidebar's right edge, which the pointer drags to make
// the sidebar wider or narrower, and a double click returns to its default
// width; the width is saved as the pointer lets go. It lies over the
// hairline the sidebar draws there, which is all that marks it, and shows
// the resize cursor.
func (a *App) sidebarEdge(width *ui.Memo[float32]) {
	c := ui.Current()
	// A drag goes from where the pointer took the edge: the sidebar's
	// width follows the pointer, which may go past where it stops, so that
	// coming back moves it only once the pointer is over it again.
	var fromX, fromW float32
	held, moved := false, false
	ui.Box().KeepFocus().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Width(sidebarEdgeGrip),
		s.Left(func() float32 { return width.Get() - sidebarEdgeGrip/2 }), s.Cursor(s.CursorResizeEW)).
		OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Clicks == 2 {
					a.setSidebarWidth(sidebarDefaultWidth)
					return
				}
				fromX, fromW, held, moved = ev.Window.X, width.Peek(), true, false
			case ui.PointerMove:
				if !held || ev.Window.X == fromX && !moved {
					return
				}
				if !moved {
					moved = true
					a.sidebarDragging.Set(true)
				}
				cur := a.settings.current.Peek()
				cur.SidebarWidth = fitSidebar(fromW+ev.Window.X-fromX, c.Size().Peek().Width)
				a.settings.current.Set(cur)
			case ui.PointerRelease:
				if held = false; moved {
					a.setSidebarWidth(a.settings.current.Peek().SidebarWidth)
					a.sidebarDragging.Set(false)
				}
			}
		})
}

// setSidebarWidth makes the sidebar w wide and saves the width.
func (a *App) setSidebarWidth(w float32) {
	if err := a.saveSettings(func(st *settings) { st.SidebarWidth = w }); err != nil {
		log.Printf("attacca: save settings: %v", err)
	}
}
