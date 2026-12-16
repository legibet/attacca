package app

import (
	"cmp"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
	"github.com/legibet/attacca/internal/player"
)

// playerBar builds the bar across the bottom of the window: the current
// track on the left, the transport and the seek bar in the centre, the
// audio format, the queue and the volume on the right. With an empty queue
// it shows no track and its transport is disabled.
func (a *App) playerBar() {
	c := ui.Current()
	text := ui.NewMemo(func() trackText {
		if t := a.play.track.Get(); t != nil {
			return describeTrack(t)
		}
		return trackText{}
	})
	cover := ui.NewMemo(func() bool { return !a.settings.current.Get().SidebarCover })
	trackW := ui.NewMemo(func() float32 { return trackWidth(c, text.Get(), cover.Get()) })
	formatW := ui.NewMemo(func() float32 { return formatWidth(c, a.play.format.Get()) })
	// The bar spans the window.
	zones := ui.NewMemo(func() playerZones { return playerLayout(c.Size().Get().Width, trackW.Get(), formatW.Get()) })
	empty := func() bool { return a.play.current.Get().ID == 0 }

	ui.Row().Style(playerBarLook).Draw(rule(edgeTop)).Children(func() {
		ui.Row().Style(s.Width(func() float32 { return zones.Get().track }), s.NoShrink(true), s.Align(s.Center)).
			Children(func() {
				ui.Show(func() bool { return a.play.track.Get() != nil }, func() { a.trackInfo(text, cover) })
			})
		ui.Column().Style(s.Width(func() float32 { return zones.Get().centre }), s.NoShrink(true), s.Gap(space1), s.Align(s.Stretch)).
			Children(func() {
				ui.Row().Style(s.Justify(s.Center), s.Align(s.Center), s.Gap(space3)).Disabled(empty).Children(func() {
					a.shuffleButton()
					a.transport()
					a.repeatButton()
				})
				a.seekBar(false)
			})
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(space1)).Children(func() {
			typeCaption.tabularFigures().textOf(a.play.format.Get).
				Style(s.TextColor(textTertiary), s.SingleLine(true), s.MarginEnd(space2)).
				Hidden(func() bool { return !zones.Get().format })
			modeButton(iconQueue, "Queue", a.queue.open.Get).OnClick(a.toggleQueue)
			a.volume()
		})
	})
}

var playerBarLook = s.Of(s.Height(playerBarHeight), s.NoShrink(true), s.Background(chrome),
	s.PaddingX(space5), s.Gap(space6), s.Align(s.Center))

// playerZones is how the player bar shares a window's width: the widths
// of the current track and of the centre, and whether the format shows.
type playerZones struct {
	track, centre float32
	format        bool
}

// playerLayout lays out the player bar in a window winW wide, for a track
// whose cover and text take trackW at their natural width and a format
// label formatW wide. The centre sits in the middle of the window while
// the track fits left of it; a longer track moves it right as far as the
// track needs, up to playerTrackMax, the format giving way first. A track
// still too long is cut short. The queue button, the mute button and the
// volume slider always show: in the narrowest window they leave the track
// as much room as the centred layout gives it.
func playerLayout(winW, trackW, formatW float32) playerZones {
	const controls = 2*controlHeight + volumeSliderWidth + 2*space1 // queue, mute, volume
	format := formatW + space2 + space1                             // with its margin and gap
	centre := min(max(winW*playerCentrePercent/100, playerCentreMin), playerCentreMax)
	room := winW - 2*space5 - 2*space6 // the three zones' room
	centred := (winW-centre)/2 - space5 - space6
	z := playerZones{track: max(centred, min(trackW, playerTrackMax)), centre: centre, format: formatW > 0}
	if z.format && z.track > room-centre-controls-format {
		z.format = false
	}
	right := float32(controls)
	if z.format {
		right += format
	}
	z.track = max(0, min(z.track, room-centre-right))
	return z
}

// trackWidth returns the width the current track takes in the player bar
// at its natural width: the cover, unless it stands in the sidebar, and
// the longest of its three lines.
func trackWidth(c *ui.Context, text trackText, cover bool) float32 {
	if text.work == "" {
		return 0
	}
	w := c.ShapeText(text.work, typeGridName.style(text.work), 0).Width
	for _, str := range []string{text.movement, text.names} {
		w = max(w, c.ShapeText(str, typeSecondary.style(str), 0).Width)
	}
	if cover {
		w += playerCoverSize + space3
	}
	return w + 1 // a DIP for rounding
}

// formatWidth returns the width of the format label, 0 for none.
func formatWidth(c *ui.Context, format string) float32 {
	if format == "" {
		return 0
	}
	return c.ShapeText(format, typeCaption.tabularFigures().style(format), 0).Width + 1
}

// trackInfo shows the cover, unless it stands in the sidebar, and the
// three lines of the current track: the work, the movement and the names.
// A click on the cover opens Now playing, one on the work or the movement
// opens the album, and each name is a link to its page. Assistive
// technology reads the three lines as the name of the button that the
// work and the movement are, and what a click on it does as its
// description. A line cut short shows whole in its tooltip.
func (a *App) trackInfo(text *ui.Memo[trackText], cover *ui.Memo[bool]) {
	ui.Show(cover, func() { a.barCover().Style(s.MarginEnd(space3)) })
	name := func() string {
		d := text.Get()
		name := d.work + ", " + d.movement
		if d.names != "" {
			name += ", " + d.names
		}
		return name
	}
	ui.Column().Style(s.Shrink(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.MinWidth(0)).Children(func() {
			// The hover plate reaches past the text, short of the cover.
			ui.ButtonBase().Label(name).Description("Shows the album").Style(trackButtonLook).
				OnClick(func() {
					if t := a.play.track.Peek(); t != nil {
						a.showAlbum(t.Album.ID, t.ID)
					}
				}).
				Children(func() {
					ui.Column().Style(s.Shrink(1), s.MinWidth(0)).Children(func() {
						typeGridName.textOf(func() string { return text.Get().work }).
							Style(s.TextColor(textPrimary), s.SingleLine(true), s.MinWidth(0)).TooltipTruncated()
						typeSecondary.textOf(func() string { return text.Get().movement }).
							Style(s.TextColor(textSecondary), s.SingleLine(true), s.MinWidth(0)).TooltipTruncated()
					})
				})
		})
		// A little apart, so that the plate under the movement keeps clear
		// of the names.
		ui.DynamicOn(a.play.track.Get, func(t *library.Track) {
			if t != nil && (len(t.Composers) > 0 || len(t.Credits) > 0) {
				a.trackNames(t).Style(s.MarginTop(space1/2), s.SingleLine(true), s.MinWidth(0)).TooltipTruncated()
			}
		})
	})
}

var trackButtonLook = s.Of(plate, s.PaddingY(space1/2), s.PaddingX(space2), s.MarginY(-space1/2), s.MarginX(-space2),
	s.Shrink(1), s.MinWidth(0), s.Justify(s.Start))

// barCover is the current track's cover in the player bar, which opens
// Now playing, with the button that moves it into the sidebar
// (placedCover).
func (a *App) barCover() ui.Element {
	return a.placedCover(false, func(cover func() library.Cover) ui.Element { return a.albumThumb(cover, playerCoverSize) })
}

// trackNames is the line of names under the movement: the composers, or
// their number when there are more than composersShown, then the
// performers, each name a link to its page. Between the names, the line
// does nothing.
func (a *App) trackNames(t *library.Track) ui.Element {
	link := func(name, path string) {
		runLink(name, textTertiary).OnClick(func() { a.showPage(path) })
	}
	return ui.RichText(func() {
		if len(t.Composers) > composersShown {
			ui.Text(plural(len(t.Composers), "composer"))
		} else {
			for i, cm := range t.Composers {
				if i > 0 {
					ui.Text(", ")
				}
				link(cm.Name, entryPath(ixComposers, cmp.Or(cm.ID, cm.Name)))
			}
		}
		for i, cr := range t.Credits {
			switch {
			case i > 0:
				ui.Text(", ")
			case len(t.Composers) > 0:
				ui.Text(" · ")
			}
			link(cr.Name, entryPath(ixPerformers, cmp.Or(cr.ID, cr.Name)))
		}
	}).Style(typeSecondary.look, s.TextColor(textTertiary))
}

// The controls of playback, which Now playing shows too.

// transport holds previous, play or pause, and next. The player bar has
// shuffle and repeat on either side of it, and Now playing at the ends of
// its row.
func (a *App) transport() {
	playing := a.play.playing.Get
	ui.Row().Style(s.Gap(space3), s.Align(s.Center)).Children(func() {
		iconButton(iconPrevious, transportIconSize, "Previous").Style(s.TextColor(textPrimary)).OnClick(a.player.Previous)
		ui.ButtonBase().Label(func() string {
			if playing() {
				return "Pause"
			}
			return "Play"
		}).Style(iconButtonLook, s.Width(controlHeight+space1), s.Height(controlHeight+space1), s.TextColor(textPrimary)).
			OnClick(a.player.Toggle).
			Children(func() {
				iconOf(iconPlay, playIconSize).Hidden(playing)
				iconOf(iconPause, playIconSize).Hidden(func() bool { return !playing() })
			})
		iconButton(iconNext, transportIconSize, "Next").Style(s.TextColor(textPrimary)).OnClick(a.player.Next)
	})
}

// shuffleButton turns shuffle on or off.
func (a *App) shuffleButton() {
	modeButton(iconShuffle, "Shuffle", a.play.shuffle.Get).
		OnClick(func() { a.player.SetShuffle(!a.play.shuffle.Peek()) })
}

// repeatButton cycles the repeat mode: off, all, one.
func (a *App) repeatButton() {
	one := func() bool { return a.play.repeat.Get() == player.RepeatOne }
	modeButton(nil, "Repeat", func() bool { return a.play.repeat.Get() != player.RepeatOff }).
		Value(func() string { return a.play.repeat.Get().String() }).
		OnClick(func() { a.player.SetRepeat(a.play.repeat.Peek().Cycle()) }).
		Children(func() {
			iconOf(iconRepeat, iconSize).Hidden(one)
			iconOf(iconRepeatOne, iconSize).Hidden(func() bool { return !one() })
		})
}

// modeButton is the shuffle, the repeat or the queue button: its icon in
// the secondary text colour while off, and in the primary over a plate
// while on. A nil icon leaves the button's children to the caller.
func modeButton(icon *ui.SVG, label string, on func() bool) ui.Element {
	b := ui.ButtonBase().Label(label).Checked(on).
		Style(iconButtonLook, s.When(on, onPlate), s.TextColor(textSecondary), s.When(on, s.TextColor(textPrimary)))
	if icon != nil {
		b.Children(func() { iconOf(icon, iconSize) })
	}
	return b
}

// seekBar shows the elapsed time, the bar and the time remaining. In the
// player bar the times stand beside the bar; under it, as in Now playing,
// they stand at its ends with the audio format between them, and
// the ends of the bar's track line up with the edges of its place. The
// position comes from the player's anchor: the bar and the times repaint
// when the anchor, the duration or the current entry change, and by
// themselves while the track plays, as what they show changes: the times
// each second, the bar each device pixel. Dragging the bar shows where it
// goes, and seeks there on release; the keys seek at once.
func (a *App) seekBar(under bool) {
	c := ui.Current()
	p := &a.play
	// value is where the slider was dragged or stepped to, in seconds,
	// which shows in place of the position while held is set: from a
	// press until the player's anchor moves on from from after the seek.
	// The press and the seek belong to the entry current as the press
	// began: another becoming current drops them, and dropped is then set
	// while the press goes on, which then seeks nowhere.
	value := ui.NewSignal(0.0)
	pressed := ui.NewSignal(false)
	held := ui.NewSignal(false)
	var from player.Anchor
	var entry player.EntryID
	dropped := false

	shown := func() bool { return p.current.Get().ID != 0 }
	position := func(now time.Time) time.Duration {
		if held.Peek() {
			return seconds(value.Peek())
		}
		return p.state.Peek().PositionAt(now)
	}
	// moving reports whether the position shown moves with the clock.
	moving := func() bool {
		st := p.state.Peek()
		return st.Anchor.Advancing && st.Duration > 0 && !held.Peek()
	}
	ui.Watch(func() player.EntryID { return p.current.Get().ID }, func(id, _ player.EntryID) {
		if held.Peek() && id != entry {
			held.Set(false)
			dropped = pressed.Peek()
		}
	})
	ui.Watch(p.anchor.Get, func(anchor, _ player.Anchor) {
		if held.Peek() && !pressed.Peek() && anchor != from {
			held.Set(false)
		}
	})
	seek := func() {
		from, entry = p.state.Peek().Anchor, p.current.Peek().ID
		held.Set(true)
		a.player.Seek(seconds(value.Peek()))
	}

	times := typeCaption.tabularFigures()
	// clockAt shows the time text gives at the position shown, if any, at
	// the end of its place or at its start.
	clockAt := func(atEnd bool, text func(pos time.Duration) (string, bool)) ui.Element {
		h := float32(seekHitHeight)
		if under {
			h = times.line()
		}
		return ui.Box().Style(s.Width(seekTimeWidth), s.Height(h), s.NoShrink(true)).Draw(func(pt *ui.Painter, r ui.Rect) {
			pos := position(pt.Now())
			str, ok := text(pos)
			if !ok {
				return
			}
			l := pt.ShapeText(str, times.look, 0)
			x := r.X
			if atEnd {
				x += r.W - l.Width
			}
			pt.Text(l, x, r.Y+(r.H-l.Height)/2, textTertiary)
			if moving() {
				pt.RepaintAfter(time.Second - pos%time.Second)
			}
		})
	}
	elapsed := func(pos time.Duration) (string, bool) {
		return clock(pos.Truncate(time.Second)), p.current.Peek().ID != 0
	}
	remaining := func(pos time.Duration) (string, bool) {
		d := p.duration.Peek()
		left := max(d.Round(time.Second)-pos.Truncate(time.Second), 0)
		return "−" + clock(left), p.current.Peek().ID != 0 && d > 0
	}

	slider := func() ui.Element {
		sl := ui.SliderBase(value, 0, func() float64 { return max(p.duration.Get().Seconds(), 1) }).
			Label("Position").
			Style(s.Height(seekHitHeight), s.PaddingX(sliderKnobSize/2)).
			Disabled(func() bool { return !shown() || p.duration.Get() == 0 })
		if under {
			sl.Style(s.MarginX(-sliderKnobSize / 2)) // the knob's room past the track
		} else {
			sl.Style(s.Grow(1))
		}
		sl.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				// The slider sets the value at the pointer after this.
				if ev.Button == 0 {
					pressed.Set(true)
					held.Set(true)
					entry, dropped = p.current.Peek().ID, false
				}
			case ui.PointerRelease, ui.PointerCancel:
				if !pressed.Peek() {
					return
				}
				pressed.Set(false)
				if dropped || ev.Kind == ui.PointerCancel {
					held.Set(false)
					return
				}
				seek()
			}
		})
		// The keys step from the position shown, and seek at once.
		sl.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods == 0 && sliderKey(k.Key) && !held.Peek() {
				value.Set(position(c.Now()).Seconds())
			}
			return false
		})
		sl.OnChange(func() {
			if !pressed.Peek() {
				seek()
			}
		})
		knob := sliderKnob(sl, pressed)
		sl.Draw(func(pt *ui.Painter, r ui.Rect) {
			st := p.state.Peek()
			if st.Current.ID == 0 {
				drawSlider(pt, r, 0, s.Transparent, 0)
				return
			}
			now := pt.Now()
			var frac float32
			if st.Duration > 0 {
				frac = float32(min(position(now).Seconds()/st.Duration.Seconds(), 1))
			}
			drawSlider(pt, r, frac, seekFill, knob.Peek())
			if moving() {
				// Again when the fill has grown by a device pixel.
				perPixel := time.Duration(float64(st.Duration) / float64((r.W-sliderKnobSize)*pt.Scale()))
				if pos := position(now); perPixel > 0 && pos < st.Duration {
					pt.RepaintAfter(perPixel - pos%perPixel)
				}
			}
		})
		return sl
	}

	var parts []ui.Element
	var box ui.Element
	if under {
		box = ui.Column().Style(s.Align(s.Stretch))
	} else {
		box = ui.Row().Style(s.Gap(space2), s.Align(s.Center))
	}
	box.Children(func() {
		if !under {
			parts = append(parts, clockAt(true, elapsed), slider(), clockAt(false, remaining))
			return
		}
		parts = append(parts, slider())
		ui.Row().Children(func() {
			parts = append(parts, clockAt(false, elapsed))
			typeCaption.tabularFigures().textOf(p.format.Get).
				Style(s.TextColor(textTertiary), s.SingleLine(true), s.TextAlign(s.Center), s.Grow(1), s.Shrink(1), s.MinWidth(0))
			parts = append(parts, clockAt(true, remaining))
		})
	})
	ui.Effect(func() {
		p.anchor.Get()
		p.duration.Get()
		p.current.Get()
		if held.Get() {
			value.Get()
		}
		for _, e := range parts {
			e.Repaint()
		}
	})
}

// sliderKey reports whether a slider takes key.
func sliderKey(key ui.Key) bool {
	switch key {
	case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown, ui.KeyPageUp, ui.KeyPageDown, ui.KeyHome, ui.KeyEnd:
		return true
	}
	return false
}

// sliderKnob returns the opacity of the knob of the slider sl, which
// fades in while the pointer is on it or pressed holds it, or the
// keyboard has moved the focus to it, and repaints sl as it changes.
func sliderKnob(sl ui.Element, pressed *ui.Signal[bool]) *ui.Animated {
	hover := ui.NewSignal(false)
	sl.OnHover(hover.Set)
	knob := ui.AnimateTo(func() float32 {
		if hover.Get() || pressed.Get() || sl.FocusVisible() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: motionHoverReveal, Ease: motionHoverRevealEase, NonMotion: true})
	ui.Effect(func() {
		knob.Get()
		sl.Repaint()
	})
	return knob
}

// volume holds the mute button and the volume slider. The volume shows
// as a number over the knob, which comes and goes with the knob.
func (a *App) volume() {
	p := &a.play
	icon := ui.NewMemo(func() *ui.SVG {
		switch v := p.volume.Get(); {
		case p.muted.Get():
			return iconMuted
		case v == 0:
			return iconVolumeNone
		case v < 50:
			return iconVolumeLow
		}
		return iconVolumeHigh
	})
	ui.ButtonBase().Label(func() string {
		if p.muted.Get() {
			return "Unmute"
		}
		return "Mute"
	}).Style(iconButtonLook, s.TextColor(textSecondary)).
		OnClick(func() { a.player.SetMuted(!p.muted.Peek()) }).
		Children(func() {
			ui.DynamicOn(icon.Get, func(svg *ui.SVG) { iconOf(svg, iconSize) })
		})

	// value is where the slider was set while pressed holds it; at rest
	// it is the player's volume, which the slider shows, and from which a
	// press or a key sets it.
	value := ui.NewSignal(float64(p.volume.Peek()))
	pressed := ui.NewSignal(false)
	ui.Watch(p.volume.Get, func(v, _ int) {
		if !pressed.Peek() {
			value.Set(float64(v))
		}
	})
	level := func() float64 {
		if pressed.Peek() {
			return value.Peek()
		}
		return float64(p.volume.Peek())
	}
	sl := ui.SliderBase(value, 0, 100).Label("Volume").
		Style(s.Width(volumeSliderWidth), s.Height(seekHitHeight), s.PaddingX(sliderKnobSize/2), s.NoShrink(true))
	sl.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 {
				pressed.Set(true)
			}
		case ui.PointerRelease, ui.PointerCancel:
			pressed.Set(false)
		}
	})
	sl.OnChange(func() { a.setVolume(int(value.Peek() + 0.5)) })
	knob := sliderKnob(sl, pressed)
	ui.Effect(func() {
		p.volume.Get()
		p.muted.Get()
		if pressed.Get() {
			value.Get()
		}
		sl.Repaint()
	})
	sl.Draw(func(pt *ui.Painter, r ui.Rect) {
		k := knob.Peek()
		muted := p.muted.Peek()
		// Quieter than the seek bar, and fainter still while muted.
		fill := textTertiary
		if muted {
			fill = seekTrack
		}
		v := level()
		head := drawSlider(pt, r, float32(v/100), fill, k)
		if k == 0 {
			return
		}
		// The value stands over the knob, kept within the slider's width
		// so that it reaches no other control. The line's room under the
		// figures adds to the gap above the knob.
		str := strconv.Itoa(int(v+0.5)) + "%"
		if muted {
			str = "Muted"
		}
		l := pt.ShapeText(str, typeCaption.tabularFigures().look, 0)
		x := min(max(head-l.Width/2, r.X), r.X+r.W-l.Width)
		pt.Text(l, x, r.Y+(r.H-sliderKnobSize)/2-space1/2-l.Height, textSecondary.Alpha(k))
	})
}

// drawSlider paints a slider in r, padded by half a knob at each side: its
// track, filled to frac with fill, and its knob at opacity knob. It returns
// where the knob's centre is.
func drawSlider(p *ui.Painter, r ui.Rect, frac float32, fill s.Color, knob float32) float32 {
	track := ui.Rect{X: r.X + sliderKnobSize/2, Y: r.Y + (r.H-seekBarHeight)/2, W: r.W - sliderKnobSize, H: seekBarHeight}
	p.Fill(track, seekTrack, seekBarHeight/2)
	head := track.X + track.W*frac
	if frac > 0 {
		p.Fill(ui.Rect{X: track.X, Y: track.Y, W: head - track.X, H: track.H}, fill, seekBarHeight/2)
	}
	if knob > 0 {
		const k = sliderKnobSize
		p.Fill(ui.Rect{X: head - k/2, Y: r.Y + (r.H-k)/2, W: k, H: k}, seekKnob.Alpha(knob), k/2)
	}
	return head
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// What the player bar and Now Playing say of a track.

// trackText is how the player bar and the system's Now Playing name a
// track, in the terms of the album page.
type trackText struct {
	work string // the work, or the title of a track without one
	// movement is the movement label, or the album's name when the track
	// has no movement text.
	movement string
	// names are the composers, then the performers: "Ludwig van Beethoven ·
	// Maurizio Pollini, Karl Böhm". More than composersShown composers are
	// counted.
	names string
}

func describeTrack(t *library.Track) trackText {
	tt := trackText{work: t.Work, movement: t.Movement}
	if tt.work == "" {
		// Without a work, the movement text is the title.
		tt.work, tt.movement = t.Movement, ""
	}
	if tt.movement == "" {
		tt.movement = t.Album.Name
	}
	tt.names = composersLine(t.Composers)
	if performers := strings.Join(creditNames(t.Credits), ", "); performers != "" {
		if tt.names != "" {
			tt.names += " · "
		}
		tt.names += performers
	}
	return tt
}
