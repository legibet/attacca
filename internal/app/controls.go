package app

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The app's own controls. Each is a function making its elements and
// returning the element a caller styles further, as with the text colour
// an icon takes.

var (
	// plate is the look of a control without a face of its own: the hover
	// fill fading in under the pointer and the pressed fill while pressed,
	// in a control's corners, none while disabled.
	plate = s.Of(s.Radius(radiusControl),
		s.Hover(s.Background(fillHover)), s.Pressed(s.Background(fillPressed)),
		s.Disabled(s.Background(s.Transparent)), hoverFade)
	// onPlate is plate's look while the control is on, as the page shown
	// in the sidebar or a filter that is on, under the hover and pressed
	// fills: given with s.When after plate.
	onPlate = s.Of(s.Background(fillSelected),
		s.Hover(s.Background(fillHover.Over(fillSelected))), s.Pressed(s.Background(fillPressed.Over(fillSelected))))

	iconButtonLook = s.Of(s.Width(controlHeight), s.Height(controlHeight), plate)

	secondaryButtonLook = s.Of(s.Height(controlHeight), s.PaddingX(space3), s.Gap(space2), plate)

	// fieldLook is a text field's: a line of body text on the raised
	// surface in a control's height, outlined with a hairline, a little
	// darker under the pointer and in the primary text colour while it has
	// the focus, its placeholder in the tertiary text colour. The accent,
	// which would read as invalid input, shows nowhere on it.
	fieldLook = s.Of(s.Height(controlHeight), s.PaddingX(space2), s.MinWidth(0),
		s.Background(raised), s.Radius(radiusControl),
		s.BorderWidth(fieldOutline), s.BorderColor(hairline),
		s.Hover(s.BorderColor(fieldHover)), s.Focused(s.BorderColor(textPrimary)),
		s.PlaceholderColor(textTertiary), s.CaretColor(textPrimary), s.SelectionColor(textSelection))
)

// iconOf makes an icon size DIPs high, in the colour of the text around it.
func iconOf(svg *ui.SVG, size float32) ui.Element {
	return ui.Icon(svg).Style(s.Width(size), s.Height(size))
}

// iconButton is a square button showing an icon size DIPs high, named for
// assistive technology by label.
func iconButton(svg *ui.SVG, size float32, label string) ui.Element {
	return ui.ButtonBase().Label(label).Style(iconButtonLook).Children(func() {
		iconOf(svg, size)
	})
}

// secondaryButton is a button outlined with a hairline, with its label
// after an icon, if any.
func secondaryButton(svg *ui.SVG, label string) ui.Element {
	return ui.ButtonBase().Label(label).Style(secondaryButtonLook).DrawOver(outline).
		Children(func() {
			if svg != nil {
				iconOf(svg, actionIconSize).Style(s.TextColor(textPrimary))
			}
			typeBodyMedium.text(label).Style(s.TextColor(textPrimary))
		})
}

// popUpButton is a button outlined as secondaryButton is, showing value
// and a caret, that opens the menu build fills: the choice of one of a
// few, as the output device in Settings. The system shows the menu.
func popUpButton(value func() string, build func(m *ui.Menu)) ui.Element {
	return ui.ButtonBase().Menu(build).Style(secondaryButtonLook).DrawOver(outline).
		Children(func() {
			typeBody.textOf(value).Style(s.TextColor(textPrimary), s.SingleLine(true))
			iconOf(iconMenu, typeCaption.size).Style(s.TextColor(textTertiary))
		})
}

// outline draws a control's hairline, one device pixel thick, as an
// element's DrawOver.
func outline(p *ui.Painter, r ui.Rect) {
	p.Border(r, hairline, 1/p.Scale(), radiusControl)
}

// checkBox is a check box with its label after it, on CheckboxBase, as
// MyGo's Checkbox fills a checked box with the accent. Its box is a
// field's while unchecked, and checked it is filled with the primary text
// colour, as the primary button is, its check drawn in the canvas colour.
func checkBox(checked *ui.Signal[bool], label string) ui.Element {
	return ui.CheckboxBase(checked).Label(label).Group().Style(s.Gap(space2), s.Align(s.Center)).
		Children(func() {
			ui.Box().Style(checkBoxLook, s.When(checked.Get, checkBoxOnLook)).Children(func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Hidden(func() bool { return !checked.Get() }).
					Draw(func(p *ui.Painter, r ui.Rect) {
						var check ui.Path
						check.MoveTo(r.X+r.W*0.22, r.Y+r.H*0.52).LineTo(r.X+r.W*0.42, r.Y+r.H*0.71).LineTo(r.X+r.W*0.78, r.Y+r.H*0.31)
						p.StrokePath(&check, checkStroke, primaryText)
					})
			})
			typeBody.text(label).Style(s.TextColor(textPrimary))
		})
}

var (
	checkBoxLook = s.Of(s.Width(checkBoxSize), s.Height(checkBoxSize), s.NoShrink(true), s.Radius(radiusCheckBox),
		s.Background(raised), s.BorderWidth(fieldOutline), s.BorderColor(hairline), s.GroupHover(s.BorderColor(fieldHover)))
	checkBoxOnLook = s.Of(s.Background(primary), s.BorderColor(primary), s.GroupHover(s.BorderColor(primary)))
)

// textField is the app's text field, as in Settings and the top bar, on
// TextInputBase: MyGo's TextInput takes the theme's accent for its focused
// border, caret and selection.
func textField(value *ui.Signal[string]) *ui.TextInputElement {
	in := ui.TextInputBase(value)
	in.Style(fieldLook)
	return in
}

// textLink is a link that looks like the text it stands in, in color,
// until the pointer is over it, when an underline in that colour fades in
// over motionHoverReveal. It goes to target, a path in the router, or with
// an empty target does what its OnClick says.
//
// A link inside a RichText is a run, which neither animates nor tells of
// the pointer: there, s.Hover(s.DecorationColor(color)) shows its
// underline at once.
func textLink[V ui.StringValue](label V, target string, color s.Color) ui.Element {
	line := ui.NewAnimatedColor(color.Alpha(0), ui.Animation{Duration: motionHoverReveal, Ease: motionHoverRevealEase})
	return ui.Link(label, target).
		Style(s.TextColor(color), s.Underline(true), s.DecorationColor(line.Get)).
		OnHover(func(in bool) {
			if in {
				line.Set(color)
			} else {
				line.Set(color.Alpha(0))
			}
		})
}

// pageLink is textLink in a view outside the router's pages, as the player
// bar and Now playing: it opens the page at path, closing Now playing.
func (a *App) pageLink(label func() string, path func() string, color s.Color) ui.Element {
	return textLink(label, "", color).OnClick(func() { a.showPage(path()) })
}

type edge uint8

const (
	edgeTop edge = iota
	edgeRight
	edgeBottom
	edgeLeft
)

// rule paints a hairline one device pixel thick along an edge of r, as an
// element's Draw.
func rule(e edge) func(p *ui.Painter, r ui.Rect) {
	return func(p *ui.Painter, r ui.Rect) {
		w := 1 / p.Scale()
		switch e {
		case edgeTop:
			r.H = w
		case edgeRight:
			r.X, r.W = r.X+r.W-w, w
		case edgeBottom:
			r.Y, r.H = r.Y+r.H-w, w
		case edgeLeft:
			r.W = w
		}
		p.Fill(r, hairline, 0)
	}
}

// rowKeys is the keyboard's way through a list of rows: the album page's
// programme, the queue and Now playing's movements. The list is one stop
// of Tab; while it has the focus, Up and Down select a row, Home and End
// the first and the last, Return does what a double click on the row
// does, and Delete and Backspace remove the row where rows can be removed.
// The selection shows as the row's hover plate, and only while the list
// has the focus from the keyboard, or a key moved in it since the pointer
// last pressed there, so that the pointer never makes one. Make it in the
// view of the list, with newRowKeys.
type rowKeys[K comparable] struct {
	sel *ui.Signal[K] // the key of the selected row
	// index is the selected row's place among the rows, which the next row
	// takes when it goes.
	index int
	// keyed is set as a key moves the selection, which shows it from then
	// on; pressed as the pointer presses in the list, which hides it until
	// a key moves it. Both last while the list keeps the focus.
	keyed, pressed *ui.Signal[bool]
	shown          *ui.Memo[bool]
}

// rowList is what the keys move through in a list: the keys of the rows
// that take the selection, in order, and what the keys do to them, by
// their place among those rows.
type rowList[K comparable] struct {
	keys func() []K
	// start is the row selected as the selection shows: the playing
	// track's, else the first.
	start  func() int
	reveal func(i int) // brings row i into view
	enter  func(i int) // Return
	remove func(i int) // Delete and Backspace, nil where rows stay
}

// newRowKeys makes list the stop of Tab whose rows the keys select.
func newRowKeys[K comparable](list ui.Element, rows rowList[K]) *rowKeys[K] {
	var none K
	k := &rowKeys[K]{sel: ui.NewSignal(none), keyed: ui.NewSignal(false), pressed: ui.NewSignal(false)}
	k.shown = ui.NewMemo(func() bool {
		return list.Focused() && (k.keyed.Get() || list.FocusVisible() && !k.pressed.Get())
	})
	pick := func(keys []K, to int) {
		to = max(0, min(to, len(keys)-1))
		k.sel.Set(keys[to])
		k.index = to
		k.keyed.Set(true)
		rows.reveal(to)
	}
	list.Focusable().FocusRing(false).
		ObserveInput(func(ev ui.InputEvent) {
			if ev.Kind == ui.InputPointerDown {
				k.keyed.Set(false)
				k.pressed.Set(true)
			}
		}).
		OnKey(func(ev ui.KeyEvent) bool {
			keys := ui.Untrack(rows.keys)
			if ev.Mods != 0 || !list.Focused() || len(keys) == 0 {
				return false
			}
			shown := k.shown.Peek()
			switch ev.Key {
			case ui.KeyUp, ui.KeyDown:
				// They move the selection shown, or else show it where the
				// list starts it.
				switch {
				case !shown:
					pick(keys, ui.Untrack(rows.start))
				case ev.Key == ui.KeyUp:
					pick(keys, k.index-1)
				default:
					pick(keys, k.index+1)
				}
			case ui.KeyHome:
				pick(keys, 0)
			case ui.KeyEnd:
				pick(keys, len(keys)-1)
			case ui.KeyEnter:
				if shown {
					rows.enter(k.index)
				}
			case ui.KeyDelete, ui.KeyBackspace:
				if rows.remove == nil {
					return false
				}
				if shown {
					// The row in its place, the next or else the one
					// before, takes the selection (below).
					rows.remove(k.index)
				}
			default:
				return false
			}
			return true
		})
	// The focus gone, the selection hides until a key or the keyboard's
	// focus shows it again.
	ui.Watch(list.Focused, func(focused, _ bool) {
		if !focused {
			k.keyed.Set(false)
			k.pressed.Set(false)
		}
	})
	// As the keyboard's focus shows it, the selection starts on the start
	// row; a key shows it where the key moved it.
	ui.Watch(k.shown.Get, func(shown, was bool) {
		keys := ui.Untrack(rows.keys)
		if shown && !was && !k.keyed.Peek() && len(keys) > 0 {
			start := ui.Untrack(rows.start)
			k.sel.Set(keys[start])
			k.index = start
			rows.reveal(start)
		}
	})
	// A row that goes leaves the selection to the one in its place.
	ui.WatchFunc(rows.keys, func(keys, _ []K) {
		if i := slices.Index(keys, k.sel.Peek()); i >= 0 {
			k.index = i
		} else if len(keys) > 0 {
			k.index = min(k.index, len(keys)-1)
			k.sel.Set(keys[k.index])
		}
	}, slices.Equal)
	return k
}

// selected returns whether the row with key shows the selection, for its
// plate (s.When(…, s.Background(fillHover))) and AccessSelected.
func (k *rowKeys[K]) selected(key K) func() bool {
	return func() bool { return k.shown.Get() && k.sel.Get() == key }
}
