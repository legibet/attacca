package app

import (
	"cmp"
	"image"
	"log"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// Now playing sets the current work as a page of a concert programme on the
// plain canvas, over the whole window: the cover, whole and as large as the
// window's height allows over the controls of playback, beside a column with
// the composer, the work, its movements, its performers and the album. The
// window under it keeps its layout, so that closing it shows the window as it
// was.
//
// The current cover stands outside it in the player bar, or at the bottom
// of the sidebar. In either place a click opens Now playing, which grows out
// of it, and a button that shows under the pointer moves the cover to the
// other place, which the settings keep.

// nowPlayingState is the Now playing view's state.
type nowPlayingState struct {
	// open is whether the view is open, and shown whether it is on the
	// window: open, or on its way out.
	open, shown *ui.Signal[bool]
	// moved is set while a click on a cover or on the close button opens
	// or closes the view, which then grows out of the cover or shrinks
	// into it (setNowPlaying).
	moved bool
	// cover is the current cover in its place outside the view, which it
	// grows out of and shrinks into (placedCover).
	cover ui.Element
	// progress is how far the view is open, from 0 to 1 (nowPlayingView).
	progress *ui.Animated
}

// setNowPlaying opens or closes Now playing: growing out of the current
// cover or shrinking into it when moved, as a click on a cover does, and
// otherwise at once. With an empty queue it has nothing to open.
func (a *App) setNowPlaying(open, moved bool) {
	np := &a.nowPlaying
	if open && a.play.track.Peek() == nil {
		return
	}
	// A click while the view grows or shrinks leaves it to arrive, as the
	// second click of a double click does.
	if moved {
		if p := np.progress.Peek(); p > 0 && p < 1 {
			return
		}
	}
	np.moved = moved
	np.open.Set(open)
	ui.Flush() // the view's motion starts, taking moved
	np.moved = false
}

// nowPlayingButton has a click on b open Now playing or close it, as open
// says: moving, when the pointer clicks it, and at once when a key or
// assistive technology does, which click it without a press.
func (a *App) nowPlayingButton(b ui.Element, open bool) ui.Element {
	pressed := false
	return b.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress {
			pressed = ev.Button == 0
		}
	}).OnKey(func(ui.KeyEvent) bool {
		pressed = false
		return false
	}).OnClick(func() {
		a.setNowPlaying(open, pressed)
		pressed = false
	})
}

// currentCover is the cover of the current track's album, none with an
// empty queue.
func (a *App) currentCover() library.Cover {
	if t := a.play.track.Get(); t != nil {
		return t.Album.Cover
	}
	return library.Cover{}
}

// coverPlace returns where the current cover shows outside Now playing,
// and its corners' radius: the picture in the player bar's square, or
// the whole cover in the sidebar. ok is false while it shows nowhere.
func (a *App) coverPlace() (r ui.Rect, radius float32, ok bool) {
	r = a.nowPlaying.cover.Bounds()
	if r.W <= 0 || r.H <= 0 {
		return r, 0, false
	}
	if a.settings.current.Peek().SidebarCover {
		return r, radiusCover, true
	}
	if t := a.play.track.Peek(); t != nil && t.Album.Cover.Width > 0 && t.Album.Cover.Height > 0 {
		r = coverRect(r, t.Album.Cover.Width, t.Album.Cover.Height)
	}
	return r, radiusThumb, true
}

// nowPlayingMotion is how far Now playing is open and how it gets there.
type nowPlayingMotion struct {
	// progress goes from 0, closed, to 1, open, in step with the clock;
	// what it moves eases it.
	progress *ui.Animated
	// opening is set on the way in. grow is set while the view grows out
	// of the cover's place from, whose corners have radius, or shrinks
	// into it; otherwise it fades where it stands.
	opening, grow bool
	from          ui.Rect
	radius        float32
}

// near returns how near the view is to the cover's place at progress p,
// from 0, open, to 1, at the cover's place: easing out on its way in and
// on its way out.
func (m *nowPlayingMotion) near(p float32) float32 {
	if m.opening {
		return 1 - motionNowPlayingEase(p)
	}
	return motionNowPlayingEase(1 - p)
}

// nowPlayingView shows Now playing over the window while it is open or on
// its way out, and returns whether it covers the window, which then draws
// nothing under it.
//
// Opened by a click on the current cover, it grows out of it: its canvas
// spreads from the cover's place to the window's edges with a floating
// panel's edge, the cover goes within it to its large place, and the rest
// fades in over the second half. Closed by a click, it does the same
// backwards, into the place the cover has outside it. With Reduce Motion
// it fades in and out where it stands, in as long. Opened or closed
// otherwise, it shows or goes at once. It is a modal layer: the window
// under it takes no input while it shows, and the focus goes back where
// it was as it goes.
func (a *App) nowPlayingView() *ui.Memo[bool] {
	c := ui.Current()
	np := &a.nowPlaying
	m := &nowPlayingMotion{progress: ui.NewAnimated(0, nowPlayingAnimation)}
	np.progress = m.progress
	ui.Watch(np.open.Get, func(open, _ bool) {
		var to float32
		if open {
			to = 1
		}
		if !np.moved {
			m.progress.Jump(to)
			return
		}
		var placed bool
		m.opening = open
		m.from, m.radius, placed = a.coverPlace()
		m.grow = placed && !c.Preferences().ReduceMotion
		m.progress.Animate(to, nowPlayingAnimation)
	})
	ui.Watch(func() bool { return np.open.Get() || m.progress.Get() > 0 }, func(shown, _ bool) { np.shown.Set(shown) })
	// With an empty queue it has nothing to show.
	ui.Watch(func() bool { return a.play.track.Get() == nil }, func(none, _ bool) {
		if none {
			np.open.Set(false)
		}
	})
	ui.Show(np.shown.Get, func() {
		ui.Overlay(func() { a.nowPlayingLayer(m) })
	})
	return ui.NewMemo(func() bool { return m.progress.Get() >= 1 })
}

// nowPlayingAnimation moves Now playing's progress, which is no motion:
// its uses move or fade by it, as Reduce Motion says.
var nowPlayingAnimation = ui.Animation{Duration: motionNowPlaying, Ease: ui.Linear, NonMotion: true}

// nowPlayingLayout is how Now playing lays out in a window: the room the
// cover takes, whole and as large as it fits, where it shows, and the
// widths of its column, with the controls under it, and of the text
// column. The cover is as large as the height allows over its controls
// and leaves the text column its narrowest beside it; the controls take
// the cover's width, or their least, and the text column the rest up to
// its measure.
type nowPlayingLayout struct {
	win        ui.Size
	box        ui.Size
	cover      ui.Rect
	left, text float32
}

// nowPlayingControlsHeight is the height of the controls under the cover,
// from the cover's bottom edge.
var nowPlayingControlsHeight = nowPlayingControlsGap + seekHitHeight + typeCaption.line() + nowPlayingButtonsGap + controlHeight + space1

// layoutNowPlaying lays out Now playing in a window win, for a cover of
// dims pixels, unknown as zero, over the error strip when strip is set.
func layoutNowPlaying(win ui.Size, dims image.Point, strip bool) nowPlayingLayout {
	w, h := win.Width, win.Height
	if strip {
		h -= errorStripHeight
	}
	l := nowPlayingLayout{win: win, box: ui.Size{
		Width:  max(0, w-2*nowPlayingMargin-nowPlayingGap-nowPlayingTextMin),
		Height: max(0, h-2*nowPlayingMargin-nowPlayingControlsHeight),
	}}
	cover := wholeSize(dims, l.box)
	l.left = max(cover.Width, nowPlayingControlsMin)
	l.text = min(nowPlayingMeasure, w-2*nowPlayingMargin-nowPlayingGap-l.left)
	// The two columns stand side by side in the middle of the row, the
	// cover in the middle of its column and of the text column's height.
	x := nowPlayingMargin + (w-2*nowPlayingMargin-l.left-nowPlayingGap-l.text)/2
	l.cover = ui.Rect{X: x + (l.left-cover.Width)/2, Y: nowPlayingMargin + (l.box.Height-cover.Height)/2,
		W: cover.Width, H: cover.Height}
	return l
}

// nowPlayingLayer is Now playing in its layer: the view, its canvas
// clipped to the place it has grown to, over the shadow of that place and
// under its hairline.
func (a *App) nowPlayingLayer(m *nowPlayingMotion) {
	c := ui.Current()
	prog := m.progress
	layout := ui.NewMemo(func() nowPlayingLayout {
		var dims image.Point
		if cv := a.currentCover(); cv.Width > 0 && cv.Height > 0 {
			dims = image.Pt(cv.Width, cv.Height)
		}
		return layoutNowPlaying(c.Size().Get(), dims, a.play.err.Get() != "")
	})
	// place returns where the canvas shows at progress p, in a window win,
	// and its corners' radius, while it grows.
	place := func(p float32, win ui.Size) (ui.Rect, float32) {
		k := m.near(p)
		r := ui.Rect{X: m.from.X * k, Y: m.from.Y * k,
			W: win.Width + (m.from.W-win.Width)*k, H: win.Height + (m.from.H-win.Height)*k}
		return r, m.radius * k
	}
	growing := func(p float32) bool { return m.grow && p > 0 && p < 1 }
	// The text and the controls show over the second half of the way in,
	// and are gone after the first half of the way out.
	fade := ui.NewMemo(func() float32 {
		switch p := prog.Get(); {
		case !m.grow:
			return 1
		case m.opening:
			return motionNowPlayingEase(max(0, 2*p-1))
		default:
			return 1 - motionNowPlayingEase(min(1, 2*(1-p)))
		}
	})

	layer := ui.Box().Style(fillWindow).Modal()
	// The edge of a floating panel, a hairline over a shadow, which the
	// clip would take with the canvas.
	layer.Draw(func(p *ui.Painter, r ui.Rect) {
		if t := prog.Peek(); growing(t) {
			at, radius := place(t, ui.Size{Width: r.W, Height: r.H})
			p.Shadow(at, radius, 0, panelShadowY, panelShadowBlur, panelShadowSpread, panelShadow)
		}
	}).DrawOver(func(p *ui.Painter, r ui.Rect) {
		if t := prog.Peek(); growing(t) {
			at, radius := place(t, ui.Size{Width: r.W, Height: r.H})
			p.Border(at, hairline, 1/p.Scale(), radius)
		}
	})
	ui.Effect(func() {
		prog.Get()
		layer.Repaint()
	})
	layer.Children(func() {
		card := ui.Column().Label("Now playing").Style(fillWindow, s.Background(canvas),
			s.ClipInset(func() s.Inset {
				p := prog.Get()
				if !growing(p) {
					return s.Inset{}
				}
				win := layout.Get().win
				r, radius := place(p, win)
				return s.Inset{Top: r.Y, Right: win.Width - r.X - r.W, Bottom: win.Height - r.Y - r.H, Left: r.X, Radius: radius}
			}),
			ui.LiveOpacity(func() float32 {
				switch p := prog.Get(); {
				case m.grow:
					return 1
				case m.opening:
					return motionNowPlayingEase(p)
				default:
					return 1 - motionNowPlayingEase(1-p)
				}
			}))
		a.layerKeys(card)
		card.Children(func() {
			ui.Shortcut(0, ui.KeyEscape, func() { a.setNowPlaying(false, false) })
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Padding(nowPlayingMargin), s.Justify(s.Center), s.Align(s.Start),
				s.Gap(nowPlayingGap)).Children(func() {
				ui.Column().Style(s.Width(func() float32 { return layout.Get().left }), s.NoShrink(true),
					s.Height(func() float32 { return layout.Get().box.Height + nowPlayingControlsHeight }),
					s.Justify(s.Center), s.Align(s.Center)).
					Children(func() {
						// The cover flies as a bitmap: painted under the pose, its
						// rounded clip would take a new mask every frame.
						a.nowPlayingButton(ui.ButtonBase().Cache().Label("Cover").Description("Closes Now playing").TabStop(false).
							Style(s.Radius(radiusCover), s.Cursor(s.CursorPointer), ui.LivePose(func() s.Transform {
								// From the cover's place, filled as its place
								// shows it, to its own.
								p := prog.Get()
								if !growing(p) {
									return s.Transform{}
								}
								to, from := layout.Get().cover, m.from
								scale := max(from.W/to.W, from.H/to.H)
								x, y := from.X+(from.W-to.W*scale)/2, from.Y+(from.H-to.H*scale)/2
								k := m.near(p)
								return s.Transform{X: (x - to.X) * k, Y: (y - to.Y) * k, Scale: 1 + (scale-1)*k,
									OriginX: s.Frac(0), OriginY: s.Frac(0)}
							})), false).
							Children(func() { a.albumWhole(a.currentCover, func() ui.Size { return layout.Get().box }) })
						a.nowPlayingControls(func() float32 { return layout.Get().left }).Style(ui.LiveOpacity(fade))
					})
				a.nowPlayingText(func() float32 { return layout.Get().text }, func() float32 { return layout.Get().box.Height }).
					Style(ui.LiveOpacity(fade))
			})
			// The band over the view, as high as the top bar: it moves the
			// window, and its close button's icon stands as far in from the
			// right edge as the back button's from the left, or clear of
			// the window buttons there.
			ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(topBarHeight),
				s.PaddingEnd(func() float32 { return topEnd(c, topBarInset) }), s.Justify(s.End), s.Align(s.Center),
				ui.LiveOpacity(fade)).
				DragWindow().
				Children(func() {
					a.nowPlayingButton(iconButton(iconClose, iconSize, "Close Now playing").Style(s.TextColor(textTertiary)), false)
				})
			ui.Column().Style(s.NoShrink(true), s.Align(s.Stretch), ui.LiveOpacity(fade)).Children(a.errorStrip)
		})
	})
}

var fillWindow = s.Of(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0))

// nowPlayingControls are the controls of playback under the cover, width
// wide: the seek bar with the times and the format under it, and a row
// with shuffle and repeat at its left end, the transport in its middle
// and the volume at its right end. The ends of the seek bar's and the
// volume's tracks line up with the cover's edges.
func (a *App) nowPlayingControls(width func() float32) ui.Element {
	return ui.Column().Style(s.Width(width), s.NoShrink(true), s.MarginTop(nowPlayingControlsGap), s.Align(s.Stretch),
		s.Gap(nowPlayingButtonsGap)).Children(func() {
		a.seekBar(true)
		ui.Row().Children(func() {
			// The mode buttons' icons line up with the cover's edge, as the
			// times do, their plates reaching past it.
			ui.Row().Style(s.Grow(1), s.Basis(0), s.Gap(space1), s.MarginStart(-(controlHeight-iconSize)/2)).Children(func() {
				a.shuffleButton()
				a.repeatButton()
			})
			a.transport()
			ui.Row().Style(s.Grow(1), s.Basis(0), s.Justify(s.End), s.Gap(space1), s.MarginEnd(-sliderKnobSize/2)).
				Children(a.volume)
		})
	})
}

// nowPlayingText is the text column, width wide, centred on the cover's
// box height high as a whole: the heading of the current work, and the
// rest of its entry under it. Where the entry is longer than the box, the
// heading stays at the top and the rest scrolls under it, fading at its
// edges. The rows of movements hang their play glyphs in the gap before
// the column, and their hover plate reaches past its edges, so the
// scrolling part is wider by as much, and by room past the plate on the
// right for the scroll bar, as in the queue.
//
// The current movement comes into the middle as the view opens, and as
// it changes while the pointer is elsewhere. The keys select a movement,
// and Return plays the album from it.
func (a *App) nowPlayingText(width, height func() float32) ui.Element {
	const hang, end = trackIndent + trackBleed, trackBleed + space2
	group := ui.NewMemo(func() *library.WorkGroup {
		if t := a.play.track.Get(); t != nil {
			return trackGroup(t)
		}
		return nil
	})
	current := ui.NewMemo(func() string {
		if t := a.play.track.Get(); t != nil {
			return t.ID
		}
		return ""
	})
	ids := ui.NewMemoFunc(func() []string {
		if g := group.Get(); g != nil && !g.Single() {
			return trackIDs(g.Tracks)
		}
		return nil
	}, slices.Equal)
	return ui.Column().Style(s.Width(width), s.Height(height), s.NoShrink(true), s.Justify(s.Center)).Children(func() {
		ui.DynamicOn(group.Get, func(g *library.WorkGroup) {
			if g != nil {
				a.nowPlayingHeading(g)
			}
		})
		// The fade at the top stands in the space under the heading, and
		// the one at the bottom past the box, so that a part that fits
		// shows none.
		over := ui.NewSignal(false)
		scroll := ui.ScrollView().Label("Movements").
			Style(s.Width(func() float32 { return hang + width() + end }), s.Grow(0), s.Shrink(1), s.MinHeight(0),
				s.MarginLeft(-hang), s.MarginRight(-end), s.MarginBottom(-nowPlayingFade)).
			ScrollbarInsets(s.Pad(nowPlayingFade, 0)).
			OnHover(over.Set).
			DrawOver(func(p *ui.Painter, r ui.Rect) {
				fade := ui.LinearGradient{Angle: 180, From: canvas, To: canvas.Alpha(0)}
				p.FillGradient(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: nowPlayingFade}, fade, 0)
				fade.From, fade.To = fade.To, fade.From
				p.FillGradient(ui.Rect{X: r.X, Y: r.Y + r.H - nowPlayingFade, W: r.W, H: nowPlayingFade}, fade, 0)
			})
		// rows are the movements' rows, by track, as last made.
		rows := map[string]ui.Element{}
		play := func(id string) {
			if lib := a.lib.Peek(); lib != nil {
				if t := lib.Track(id); t != nil {
					a.playTracks(t.Album.Tracks, slices.Index(t.Album.Tracks, t))
				}
			}
		}
		keys := newRowKeys(scroll, rowList[string]{
			keys:   ids.Get,
			start:  func() int { return max(0, slices.Index(ids.Get(), current.Get())) },
			reveal: func(i int) { rows[ids.Peek()[i]].ScrollIntoView(ui.ScrollIntoViewOptions{}) },
			enter:  func(i int) { play(ids.Peek()[i]) },
		})
		marked := ui.NewSelector(current)
		scroll.Children(func() {
			ui.DynamicOn(group.Get, func(g *library.WorkGroup) {
				if g == nil {
					return
				}
				clear(rows)
				ui.Column().Style(s.Padding(nowPlayingFade, end, nowPlayingFade, hang), s.Gap(space6)).Children(func() {
					if !g.Single() {
						// A list to assistive technology, whose options say
						// which the keys selected, as the programme's and the
						// queue's rows are.
						ui.Column().Role(ui.RoleListBox).Children(func() {
							for _, t := range g.Tracks {
								rows[t.ID] = a.nowPlayingMovement(t, marked, keys, play)
							}
						})
					}
					a.nowPlayingEntry(g)
				})
				ui.Watch(current.Get, func(id, _ string) {
					if r, ok := rows[id]; ok && !over.Peek() {
						r.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center})
					}
				})
			})
		})
	})
}

// trackGroup returns the work group of t on its album: its work of
// several tracks, or the group of t alone.
func trackGroup(t *library.Track) *library.WorkGroup {
	i := slices.IndexFunc(t.Album.Groups, func(g *library.WorkGroup) bool { return slices.Contains(g.Tracks, t) })
	return t.Album.Groups[i]
}

// nowPlayingHeading heads the entry of the work g: the composers, each a
// link to their page, the work, and the movement text of a single piece.
// A track without a work shows its title in the work's place.
func (a *App) nowPlayingHeading(g *library.WorkGroup) {
	t := g.Tracks[0]
	name, movement := t.Work, t.Movement
	if name == "" {
		name, movement = t.Movement, ""
	}
	ui.Column().Style(s.NoShrink(true)).Children(func() {
		switch cs := t.Composers; {
		case len(cs) > composersShown:
			typeBody.text(plural(len(cs), "composer")).Style(s.TextColor(textSecondary), s.MarginBottom(space3))
		case len(cs) > 0:
			ui.RichText(func() {
				for i, cm := range cs {
					if i > 0 {
						ui.Text(", ")
					}
					runLink(cm.Name, textSecondary).OnClick(func() { a.showPage(entryPath(ixComposers, cmp.Or(cm.ID, cm.Name))) })
				}
			}).Style(typeBody.look, s.TextColor(textSecondary), s.Pretty(true), s.MarginBottom(space3))
		}
		typeNowPlaying.text(title(name)).Style(s.TextColor(textPrimary), s.Balance(true))
		if g.Single() && movement != "" {
			typeBody.text(movement).Style(s.TextColor(textSecondary), s.Pretty(true), s.MarginTop(space3))
		}
	})
}

// nowPlayingEntry is the rest of the entry of the work g, under its
// movements: its performers with their roles, and the album with its
// labels and years, the names each a link to their page.
func (a *App) nowPlayingEntry(g *library.WorkGroup) {
	al := g.Tracks[0].Album
	if len(g.Credits) > 0 {
		ui.Column().Style(s.Gap(space1 / 2)).Children(func() {
			for _, cr := range g.Credits {
				ui.Row().Style(s.Wrap(true), s.GapX(space2), s.Align(s.Baseline)).Children(func() {
					path := entryPath(ixPerformers, cmp.Or(cr.ID, cr.Name))
					a.pageLink(func() string { return cr.Name }, func() string { return path }, textPrimary).Style(typeBody.look)
					if len(cr.Roles) > 0 {
						typeSecondary.text(strings.Join(cr.Roles, ", ")).Style(s.TextColor(textSecondary))
					}
				})
			}
		})
	}
	var years []string
	if !al.Recorded.IsZero() {
		years = append(years, "Recorded "+al.Recorded.String())
	}
	if al.ReleaseYear > 0 {
		years = append(years, "Released "+strconv.Itoa(al.ReleaseYear))
	}
	ui.RichText(func() {
		runLink(title(al.Name), textSecondary).OnClick(func() {
			if t := a.play.track.Peek(); t != nil {
				a.showAlbum(t.Album.ID, t.ID)
			}
		})
		for _, l := range al.Labels {
			ui.Text(" · ")
			runLink(l, textTertiary).OnClick(func() { a.showPage(entryPath(ixLabels, l)) })
		}
		for _, y := range years {
			ui.Text(" · " + y)
		}
	}).Style(typeSecondary.look, s.TextColor(textTertiary), s.Pretty(true))
}

// nowPlayingMovement is the row of the movement t, as on the album page:
// its text and its duration, the current one in the accent with the play
// glyph hanging before it, which shows before another under the pointer
// or selected by the keys. A click plays the album from it, as a double
// click on the album page does, and it has the album page's menu.
func (a *App) nowPlayingMovement(t *library.Track, current *ui.Selector[string], keys *rowKeys[string], play func(id string)) ui.Element {
	on := func() bool { return current.Is(t.ID) }
	selected := keys.selected(t.ID)
	glyph := func() bool { return on() || selected() }
	line := typeBody.line()
	return ui.Row().Group().Label("Play "+t.Movement).Role(ui.RoleOption).AccessSelected(selected).
		Style(trackRowLook, s.Align(s.Start), s.Gap(space3), s.MarginLeft(-(trackIndent + trackBleed)),
			s.PaddingY(trackRowPaddingY), s.Cursor(s.CursorPointer), s.When(selected, s.Background(fillHover))).
		OnClick(func() { play(t.ID) }).
		ContextMenu(func(m *ui.Menu) { a.tracksMenu(m, []string{t.ID}) }).
		Children(func() {
			ui.Box().Style(s.Width(trackGutterWidth), s.Height(line), s.NoShrink(true)).Children(func() {
				iconOf(iconPlay, trackGlyphSize).
					Style(gutterGlyphLook, s.Top((line-trackGlyphSize)/2), s.When(glyph, s.Opacity(1)), s.When(on, s.TextColor(accent)))
			})
			typeBody.text(t.Movement).
				Style(s.TextColor(textPrimary), s.When(on, s.TextColor(accent)), s.Pretty(true), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			durationText(t.Duration, line)
		})
}

// The cover outside Now playing.

// setSidebarCover moves the current cover into the sidebar, or back into
// the player bar, and saves the choice.
func (a *App) setSidebarCover(on bool) {
	if err := a.saveSettings(func(st *settings) { st.SidebarCover = on }); err != nil {
		log.Printf("attacca: save settings: %v", err)
	}
}

// sidebarCover shows the current cover at the bottom of the sidebar while
// it stands there: whole, as large as fits in box, the room under the
// entries, so that in a low window it gives way to them.
func (a *App) sidebarCover(box func() ui.Size) {
	ui.Show(func() bool { return a.settings.current.Get().SidebarCover && a.play.track.Get() != nil }, func() {
		ui.Spacer().Style(s.MinHeight(sidebarCoverGap))
		a.placedCover(true, func(cover func() library.Cover) ui.Element { return a.albumWhole(cover, box) }).
			Style(s.AlignSelf(s.Center))
	})
}

// placedCover shows the current cover, as view makes it, in its place
// outside Now playing, in the sidebar or the player bar: a click on it
// opens Now playing, which grows out of it, and the button over its top
// right corner, which shows under the pointer, moves it to the other
// place.
func (a *App) placedCover(inSidebar bool, view func(cover func() library.Cover) ui.Element) ui.Element {
	icon, label, inset, radius := iconCoverToSidebar, "Show cover in sidebar", float32(space1/2), float32(radiusThumb)
	if inSidebar {
		icon, label, inset, radius = iconCoverToBar, "Show cover in player bar", space2, radiusCover
	}
	return ui.Box().Group().Style(s.NoShrink(true)).Children(func() {
		a.nowPlayingButton(ui.ButtonBase().Label("Now playing").Style(s.Radius(radius), s.Cursor(s.CursorPointer)), true).
			Children(func() { view(a.currentCover).Ref(&a.nowPlaying.cover) })
		ui.ButtonBase().Label(label).Tooltip(label).Style(coverButtonLook, s.Top(inset), s.Right(inset)).
			OnClick(func() { a.setSidebarCover(!inSidebar) }).
			Children(func() { iconOf(icon, coverButtonIconSize).Style(s.TextColor(coverButtonIcon)) })
	})
}

// coverButtonLook is the button over a cover: its icon on a small dark
// plate with a light ring and a soft shadow, which holds its edge on a
// dark cover and on a light one. It fades in while the pointer is over
// the cover, or the keyboard has moved to it.
var coverButtonLook = s.Of(s.Position(s.Absolute), s.Width(coverButtonSize), s.Height(coverButtonSize),
	s.Radius(coverButtonSize/2), s.Background(coverButton), s.Hover(s.Background(coverButtonHover)),
	s.BorderWidth(1), s.BorderColor(coverButtonRing),
	s.Shadow(s.BoxShadow{Y: coverButtonShadowY, Blur: coverButtonShadowBlur, Color: coverButtonShadow}),
	s.Opacity(0), s.GroupHover(s.Opacity(1)), s.FocusVisible(s.Opacity(1)), hoverFade)
