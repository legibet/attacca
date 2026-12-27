package app

import (
	"cmp"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// view builds the window: the sidebar, the page area and the queue panel
// when open side by side, the error strip and the player bar across the
// bottom, and over them, in layers, Now playing while it shows, and the
// enlarged cover, Get info and the command palette while they are open,
// the later over the earlier. Each page builds its own top bar (topBar),
// as what the bar holds is the page's.
func (a *App) view() {
	c := ui.Current()
	c.SetThemes(lightTheme, darkTheme)
	sidebarW := ui.NewMemo(func() float32 {
		return fitSidebar(cmp.Or(a.settings.current.Get().SidebarWidth, sidebarDefaultWidth), c.Size().Get().Width)
	})
	pageW := ui.NewMemo(func() float32 {
		w := c.Size().Get().Width - sidebarW.Get()
		if a.queue.open.Get() {
			w -= queueWidth
		}
		return w
	})
	covered := a.nowPlayingView()
	root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
	a.playbackKeys(root)
	a.notify()
	a.followMenus()
	root.Children(func() {
		// What Now playing covers keeps its layout, which tells where the
		// cover is outside it, and draws nothing.
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch), s.Invisible(covered)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
				a.sidebar(sidebarW)
				a.pages(pageW).Style(s.Grow(1), s.MinWidth(0))
				a.queuePanel()
				a.sidebarEdge(sidebarW)
			})
			a.errorStrip()
			a.playerBar()
		})
	})
	a.toasts(sidebarW)
	a.enlargedCover()
	a.infoPanel()
	a.commandPalette()
}

// playbackKeys has Space play and pause in root, the column around
// everything, unless the focus takes text. Keys go to the focus and the
// elements around it, so root takes the focus whenever nothing else has
// it: as the window opens, when a field lets go of it, and when what had
// it goes away. Taking Space before a focused button, it plays rather than
// clicks; a field leaves it to be typed. The Playback menu has the other
// keys.
//
// The layers over the window that take the focus, Now playing, the
// enlarged cover, Get info and the palette, are not inside root: while
// one shows the focus is theirs (layerKeys). One closing gives the focus
// back to where it was once the effects of its closing have run, so root
// takes it then, and only if that place is gone.
func (a *App) playbackKeys(root ui.Element) {
	c := ui.Current()
	a.spacePlays(root.Focusable().TabStop(false).FocusRing(false))
	layerOpen := func() bool {
		return a.nowPlaying.shown.Get() || a.enlarged.open.Get() || a.info.open.Get() || a.palette.open.Get()
	}
	type focusAt struct{ root, layer bool }
	ui.Watch(func() focusAt { return focusAt{root.FocusWithin(), layerOpen()} }, func(f, was focusAt) {
		switch {
		case f.root || f.layer:
		case was.layer:
			c.Post(func() {
				if !root.FocusWithin() && !layerOpen() {
					root.Focus()
				}
			})
		default:
			root.Focus()
		}
	})
}

// layerKeys has panel, a layer over the window that takes the focus,
// take it as it opens, and Space play and pause there as in the window.
func (a *App) layerKeys(panel ui.Element) {
	a.spacePlays(panel.Focusable().TabStop(false).FocusRing(false)).Focus()
}

// spacePlays has Space play and pause wherever the focus is within el,
// also on a button, which Return clicks; a text field leaves it to be
// typed.
func (a *App) spacePlays(el ui.Element) ui.Element {
	c := ui.Current()
	return el.OnKey(func(k ui.KeyEvent) bool {
		if k.Key != ui.KeySpace || k.Mods != 0 || c.FocusTakesText() {
			return false
		}
		a.player.Toggle()
		return true
	})
}

// notify shows the notices as toasts as they come.
func (a *App) notify() {
	c := ui.Current()
	ui.WatchFunc(a.notices.Get, func(notices, _ []ui.Toast) {
		if len(notices) == 0 {
			return
		}
		for _, t := range notices {
			c.AddToast(t)
		}
		a.notices.Set(nil)
	}, nil)
}

// toasts shows the toasts near the bottom of the page area, above the
// player bar.
func (a *App) toasts(sidebarW *ui.Memo[float32]) {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(s.Position(s.Absolute), s.Align(s.Center), s.Gap(space2),
			s.Left(func() float32 { return sidebarW.Get() + space4 }),
			s.Right(func() float32 {
				if a.queue.open.Get() {
					return queueWidth + space4
				}
				return space4
			}),
			s.Bottom(func() float32 {
				if a.play.err.Get() != "" {
					return playerBarHeight + errorStripHeight + space4
				}
				return playerBarHeight + space4
			}))
	}, func(t ui.ToastParts) {
		t.Root.Style(toastLook).Children(func() {
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(space1/2), s.PaddingTop(space1/2)).Children(func() {
				typeBody.text(t.Title).Style(s.TextColor(textPrimary))
				if t.Description != "" {
					typeSecondary.text(t.Description).Style(s.TextColor(textSecondary))
				}
			})
			t.CloseButton().Label("Close").Style(iconButtonLook).Children(func() {
				iconOf(iconClose, iconSize).Style(s.TextColor(textSecondary))
			})
		})
	})
}

var toastLook = s.Of(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(space3), s.MaxWidth(toastMaxWidth),
	s.Padding(space3, space2, space3, space4), s.Radius(radiusPanel),
	s.Background(raised), s.BorderWidth(1), s.BorderColor(hairline),
	s.Shadow(s.BoxShadow{Y: panelShadowY, Blur: panelShadowBlur, Spread: panelShadowSpread, Color: panelShadow}),
	s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)), toastFade)

// errorStrip says, while the player reports one, what failed, with a way
// to try again and one to close it.
func (a *App) errorStrip() {
	ui.Show(func() bool { return a.play.err.Get() != "" }, func() {
		ui.Row().Style(s.Height(errorStripHeight), s.NoShrink(true), s.Background(chrome), s.PaddingX(space5), s.Gap(space2), s.Align(s.Center)).
			Draw(rule(edgeTop)).
			Children(func() {
				typeBody.textOf(a.play.err.Get).Style(s.TextColor(textPrimary), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(0)).
					TooltipTruncated()
				secondaryButton(nil, "Try again").OnClick(a.player.Resume)
				iconButton(iconClose, iconSize, "Close").Style(s.TextColor(textSecondary)).OnClick(a.player.DismissError)
			})
	})
}

// pageBar is what a page shows in the top bar.
type pageBar struct {
	title func() string
	// detail follows the title, quieter: a count, or a performer's roles
	// and count; nil for none. detailTip, if set, is its tooltip.
	detail, detailTip func() string
	// menus stand at the right: the filters, the sort and the cover size.
	menus []barMenu
	// filter is the text of the page's filter field, which stands last,
	// or nil for a page without one; filterShown, if set, says while the
	// page has it (hasFilterField).
	filter      *ui.Signal[string]
	filterShown func() bool
}

// hasFilter reports whether the bar shows its filter field.
func (bar pageBar) hasFilter() bool {
	return bar.filter != nil && (bar.filterShown == nil || bar.filterShown())
}

// barMenu is a button of the top bar that opens a menu: a filter or the
// order of the page, showing its choice, or the cover size, an icon.
type barMenu struct {
	label func() string // names it for assistive technology, and is an icon's tooltip
	// prefix stands quietly before the value, as "Sort by". An empty value
	// shows the icon.
	prefix string
	value  func() string
	icon   *ui.SVG
	// From the step shortAt on, unless it is 0, short takes the value's
	// place where room is short, or the icon the button's for an empty
	// short, while the menu is not on.
	shortAt int
	short   string
	on      func() bool // a filter that is on; nil for a menu never on
	visible func() bool // while the bar shows it; nil for always
	build   func(m *ui.Menu)
}

func (m barMenu) isVisible() bool { return m.visible == nil || m.visible() }

// How a top bar gives way where room is short, so that the title keeps
// its room. The filter field narrows first, to its least width, and then
// each step comes after the one before: the sort shrinks to its icon, a
// filter that is off to its icon or "All", the detail after the title
// goes, and a filter that is on shrinks to its icon on its plate. Only
// then is the title cut short.
const (
	barFull = iota
	barSortIcon
	barShortFilters
	barNoDetail
	barFilterIcon
)

// barLayout is how a top bar lays out: the step it is at, and the width of
// its filter field.
type barLayout struct {
	step   int
	fieldW float32
}

// topBarInset places the back button's icon on the edge of the page's
// content.
const topBarInset = pagePadding - (controlHeight-iconSize)/2

// shown returns what m shows at a step of barFull and the rest: its value
// or short form, or "" for its icon.
func (m barMenu) shown(step int) string {
	on := m.on != nil && m.on()
	switch {
	case on && step >= barFilterIcon:
		return ""
	case !on && m.shortAt > barFull && step >= m.shortAt:
		return m.short
	}
	return m.value()
}

// topBarLayout returns how bar lays out in width DIPs, of which end are
// the padding at its right end: at the first step at which it fits, or
// barFilterIcon when none does, its filter field taking the room left,
// from its least width to its full one.
func topBarLayout(c *ui.Context, bar pageBar, width, end float32) barLayout {
	textW := func(t textStyle, str string) float32 {
		return c.ShapeText(str, t.style(str), 0).Width + 1 // a DIP for rounding
	}
	for step := barFull; ; step++ {
		// The back and forward buttons, the title and the room after it.
		w := topBarInset + 2*controlHeight + space3 + textW(typePageTitle, bar.title()) + space4 + end
		if bar.detail != nil && step < barNoDetail {
			w += space3 + textW(typeBodyTabular, bar.detail())
		}
		menus := 0
		for _, m := range bar.menus {
			if !m.isVisible() {
				continue
			}
			if menus > 0 {
				w += space1
			}
			menus++
			if v := m.shown(step); v == "" {
				w += controlHeight
			} else {
				w += 2*space2 + textW(typeBody, v) + space1 + typeCaption.size
				if m.prefix != "" {
					w += textW(typeBody, m.prefix) + space1
				}
			}
		}
		var fieldW float32
		if bar.hasFilter() {
			if menus > 0 {
				w += space3
			}
			fieldW = max(filterFieldMinWidth, min(filterFieldWidth, width-w))
			w += fieldW
		}
		if w <= width || step == barFilterIcon {
			return barLayout{step, fieldW}
		}
	}
}

// topEnd returns the padding at the right end of a band along the top of
// the window that reaches its right edge: least, or what keeps the band
// clear of window buttons there, where GNOME puts them. The buttons of
// macOS stand over the sidebar, and a desktop that draws no title bars has
// none.
func topEnd(c *ui.Context, least float32) float32 {
	if right := c.TitleBar().Get().Right; right > 0 {
		return max(least, right+space2)
	}
	return least
}

// page builds a page: the top bar over the content, or over what
// noLibrary says while no library is shown.
func (a *App) page(bar pageBar, content func()) {
	a.topBar(bar)
	ui.Show(func() bool { return a.lib.Get() != nil }, content, a.noLibrary)
}

var topBarLook = s.Of(s.Height(topBarHeight), s.PaddingStart(topBarInset), s.NoShrink(true), s.Align(s.Center))

// topBar builds the bar over the page: back and forward, the page title
// with what the page adds to it, and at the right the page's menus and
// its filter field. It moves the window as a title bar does.
func (a *App) topBar(bar pageBar) {
	c := ui.Current()
	row := ui.Row()
	end := ui.NewMemo(func() float32 {
		if a.queue.open.Get() {
			return pagePadding
		}
		return topEnd(c, pagePadding) // the bar reaches the window's right edge
	})
	layout := ui.NewMemo(func() barLayout {
		w := row.Size().Get().Width
		if w == 0 {
			return barLayout{barFull, filterFieldWidth} // not laid out yet
		}
		return topBarLayout(c, bar, w, end.Get())
	})
	step := func() int { return layout.Get().step }
	row.Style(topBarLook, s.PaddingEnd(end)).DragWindow().Draw(rule(edgeBottom)).Children(func() {
		iconButton(iconBack, iconSize, "Back").Disabled(func() bool { return !a.nav.CanGoBack() }).OnClick(a.nav.Back)
		iconButton(iconForward, iconSize, "Forward").Disabled(func() bool { return !a.nav.CanGoForward() }).OnClick(a.nav.Forward)
		ui.Row().Style(s.Shrink(1), s.MinWidth(0), s.MarginStart(space3), s.Align(s.Baseline)).Children(func() {
			typePageTitle.textOf(bar.title).Style(s.TextColor(textPrimary), s.SingleLine(true), s.Shrink(1), s.MinWidth(0)).
				TooltipTruncated()
			if bar.detail != nil {
				d := typeBodyTabular.textOf(bar.detail).
					Style(s.TextColor(textTertiary), s.SingleLine(true), s.MarginStart(space3), s.Shrink(1), s.MinWidth(0)).
					Hidden(func() bool { return step() >= barNoDetail })
				if bar.detailTip != nil {
					d.Tooltip(bar.detailTip)
				}
			}
		})
		ui.Spacer().Style(s.MinWidth(space4))
		if len(bar.menus) > 0 {
			ui.Row().Style(s.Gap(space1), s.NoShrink(true)).Children(func() {
				for _, m := range bar.menus {
					ui.Show(m.isVisible, func() { menuButton(m, step) })
				}
			})
		}
		ui.Show(bar.hasFilter, func() {
			if len(bar.menus) > 0 {
				ui.Box().Style(s.Width(space3), s.NoShrink(true))
			}
			filterField(bar.filter, a.filterFocus, func() float32 { return layout.Get().fieldW })
		})
	})
}

// filterField is the field that narrows the page's list to what its text
// matches, width DIPs wide. Escape in it clears it, as does the button
// that stands in it while it holds text; Escape in an empty field lets go
// of the focus, so that Space plays again. Each request counted in focus
// after it is made gives it the focus, its text selected, while its page
// shows (focusFilter).
func filterField(text *ui.Signal[string], focus *ui.Signal[int], width func() float32) {
	c := ui.Current()
	const inset = (controlHeight - clearButtonSize) / 2
	held := func() bool { return text.Get() != "" }
	ui.Box().Style(s.Width(width), s.NoShrink(true)).Children(func() {
		in := textField(text).Placeholder("Filter").
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key != ui.KeyEscape || k.Mods != 0 {
					return false
				}
				if k.Text() == "" {
					c.Blur()
				} else {
					k.SetText("")
				}
				return true
			})
		in.Label("Filter").Style(s.Width(s.Fill), s.When(held, s.PaddingEnd(inset+clearButtonSize)))
		// A field hidden with its page takes no focus.
		asked := focus.Peek()
		ui.Watch(focus.Get, func(n, _ int) {
			if n != asked {
				asked = n
				in.Focus()
				in.SetTextSelection(0, utf8.RuneCountInString(text.Peek()))
			}
		})
		// The button keeps the focus in the field, and is no stop of Tab.
		ui.Show(held, func() {
			ui.ButtonBase().Label("Clear filter").KeepFocus().TabStop(false).
				Style(clearButtonLook, s.Top(inset), s.Right(inset)).
				OnClick(func() { text.Set("") }).
				Children(func() { iconOf(iconClose, clearIconSize).Style(s.TextColor(textTertiary)) })
		})
	})
}

var clearButtonLook = s.Of(s.Position(s.Absolute), s.Width(clearButtonSize), s.Height(clearButtonSize), plate)

// menuButton is the button of the top bar's menu m, showing its value or
// its short form at the bar's step, after its quiet prefix, if any, or for
// an empty value its icon, with its label as the tooltip. A filter that
// is on stands on the plate of a control that is on, as shuffle does, in
// the text colour.
func menuButton(m barMenu, step func() int) {
	value := func() string { return m.shown(step()) }
	on := func() bool { return m.on != nil && m.on() }
	valueLook := s.Of(s.TextColor(textSecondary), s.When(on, s.TextColor(textPrimary)))
	ui.DynamicOn(func() bool { return value() == "" }, func(asIcon bool) {
		b := ui.ButtonBase().Label(m.label).Menu(m.build)
		if asIcon {
			b.Style(iconButtonLook, s.When(on, onPlate)).Tooltip(m.label).Children(func() {
				iconOf(m.icon, iconSize).Style(valueLook)
			})
			return
		}
		b.Style(s.Height(controlHeight), s.PaddingX(space2), s.Gap(space1), s.NoShrink(true), plate, s.When(on, onPlate)).
			Children(func() {
				if m.prefix != "" {
					typeBody.text(m.prefix).Style(s.TextColor(textTertiary), s.SingleLine(true))
				}
				typeBody.textOf(value).Style(valueLook, s.SingleLine(true))
				iconOf(iconMenu, typeCaption.size).Style(s.TextColor(textTertiary))
			})
	})
}

// message fills a page with a short message: why it is empty.
func message(title, detail string) {
	ui.Column().Style(messageLook, s.Gap(space1)).Children(func() {
		typeBody.text(title).Style(s.TextColor(textSecondary))
		if detail != "" {
			typeSecondary.text(detail).Style(s.TextColor(textTertiary), s.TextAlign(s.Center), s.MaxWidth(messageWidth))
		}
	})
}

var messageLook = s.Of(s.Grow(1), s.Padding(pagePadding), s.Justify(s.Center), s.Align(s.Center))

// libraryStage is what a page without a library says of it.
type libraryStage struct {
	stage int // one of the stages below
	err   string
}

const (
	stageNoServer = iota
	stageReading
	stageSyncing
	stageFailed
	stageNone
)

// noLibrary says, in a page that has no library to show, why.
func (a *App) noLibrary() {
	ui.DynamicOn(func() libraryStage {
		switch st := a.libState.Get(); {
		case !st.configured:
			return libraryStage{stage: stageNoServer}
		case st.reading:
			return libraryStage{stage: stageReading}
		case st.syncing:
			return libraryStage{stage: stageSyncing}
		case st.err != nil:
			return libraryStage{stage: stageFailed, err: libraryError(st.err)}
		}
		return libraryStage{stage: stageNone}
	}, func(st libraryStage) {
		switch st.stage {
		case stageNoServer:
			// One line, and the way to set a server up.
			ui.Column().Style(messageLook, s.Gap(space4)).Children(func() {
				typeBody.text("No server is connected").Style(s.TextColor(textSecondary))
				secondaryButton(nil, "Open Settings").OnClick(a.openSettings)
			})
		case stageReading:
			// The copy on disk is on its way: the plain canvas, briefly.
		case stageSyncing:
			message("Loading the library…", "")
		case stageFailed:
			ui.Column().Style(messageLook, s.Gap(space4)).Children(func() {
				ui.Column().Style(s.Align(s.Center), s.Gap(space1)).Children(func() {
					typeBody.text("Couldn’t load the library").Style(s.TextColor(textSecondary))
					if st.err != "" {
						typeSecondary.text(st.err).Style(s.TextColor(textTertiary), s.TextAlign(s.Center), s.MaxWidth(messageWidth))
					}
				})
				ui.Row().Style(s.Gap(space2)).Children(func() {
					secondaryButton(nil, "Try again").OnClick(a.refreshLibrary)
					secondaryButton(nil, "Open Settings").OnClick(a.openSettings)
				})
			})
		default:
			message("No library", "")
		}
	})
}
