package app

import (
	"fmt"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// This file holds the design tokens (docs/design.md "Visual Language"): every
// colour, type style, radius, spacing, size and duration the views use.
// Views take their values from here and never use raw literals for them.

// Colour. Each colour is a pair, light and dark, which the window resolves
// as it paints in its appearance.

// Neutrals are OKLCH greys tinted warm: hue 85, with a chroma at most 0.006.
const (
	neutralHue    = 85
	neutralChroma = 0.005
)

func neutral(l float32) s.Color { return s.Oklch(l, neutralChroma, neutralHue) }

var (
	canvas   = s.LightDark(neutral(0.985), neutral(0.18)) // the page area
	chrome   = s.LightDark(neutral(0.965), neutral(0.15)) // the sidebar and the player bar
	raised   = s.LightDark(neutral(1.0), neutral(0.22))   // popovers and the command palette
	hairline = s.LightDark(neutral(0.90), s.RGBA(255, 255, 255, 0.08))

	textPrimary   = s.LightDark(neutral(0.22), neutral(0.93))
	textSecondary = s.LightDark(neutral(0.40), neutral(0.76))
	// textTertiary is the quietest text that carries information, as
	// numbers and labels: it keeps a contrast of 4.5:1 on every surface.
	textTertiary = s.LightDark(neutral(0.54), neutral(0.61))

	// accent is the rubric red: the playing track, a favorite, the focus
	// ring. It never fills a large area.
	accent = s.LightDark(s.Oklch(0.55, 0.17, 30), s.Oklch(0.70, 0.15, 32))

	fillHover    = textPrimary.Alpha(0.06)                                           // under a control the pointer is over
	fillPressed  = textPrimary.Alpha(0.10)                                           // under a control being pressed
	fillSelected = textPrimary.Alpha(0.08)                                           // under a control that is on, as the chosen sidebar entry or shuffle, and the palette's selected result
	fillField    = s.LightDark(neutral(0.22).Alpha(0.05), neutral(0.93).Alpha(0.06)) // the palette's tiles for a person or a label

	// A text field's outline under the pointer, and the highlight of the
	// text selected in it.
	fieldHover    = s.LightDark(neutral(0.90).Mix(neutral(0.22), 0.25), s.RGBA(255, 255, 255, 0.08).Mix(neutral(0.93), 0.25))
	textSelection = s.LightDark(neutral(0.22).Alpha(0.14), neutral(0.93).Alpha(0.22))

	// The primary button (the album's Play) is filled with the text colour
	// and lettered in the canvas colour.
	primary        = textPrimary
	primaryHover   = textPrimary.Alpha(0.9)
	primaryPressed = textPrimary.Alpha(0.8)
	primaryText    = canvas

	backdrop    = s.RGBA(0, 0, 0, 0.72)                                     // dims the window behind the enlarged cover
	scrim       = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.30)) // dims the window a little behind Get info
	panelShadow = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.40)) // under a floating panel, as a toast

	// The seek bar and the volume slider: the track, the part played or
	// the level, and the knob that shows under the pointer.
	seekTrack = s.LightDark(neutral(0.22).Alpha(0.12), neutral(0.93).Alpha(0.14))
	seekFill  = textSecondary
	seekKnob  = textPrimary

	// A cover stands for a physical object: a placeholder while it loads,
	// an outline that holds its edge against any background, and a soft
	// shadow in two layers.
	coverPlaceholder = s.LightDark(neutral(0.93), neutral(0.24))
	coverOutline     = s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.08))
	coverShadowNear  = s.LightDark(s.RGBA(0, 0, 0, 0.10), s.RGBA(0, 0, 0, 0.30))
	coverShadowFar   = coverShadowNear

	// The plate of the button a cover shows under the pointer, which moves
	// it between the player bar and the sidebar, its icon, and the light
	// ring and the shadow that hold its edge on a dark picture and on a
	// light one: the same in both appearances, as they stand on the
	// picture.
	coverButton       = s.RGBA(0, 0, 0, 0.55)
	coverButtonHover  = s.RGBA(0, 0, 0, 0.75)
	coverButtonIcon   = s.RGBA(255, 255, 255, 1)
	coverButtonRing   = s.RGBA(255, 255, 255, 0.5)
	coverButtonShadow = s.RGBA(0, 0, 0, 0.35)
)

// The window's themes, which MyGo's own widgets, the focus ring and the
// text selection take: the app's colours on MyGo's light and dark ones.
var lightTheme, darkTheme = appTheme(ui.LightTheme(), false), appTheme(ui.DarkTheme(), true)

func appTheme(base *ui.Theme, dark bool) *ui.Theme {
	side := func(c s.Color) s.Color {
		light, darkSide, _ := c.Pair()
		if dark {
			return darkSide
		}
		return light
	}
	t := base.WithAccent(side(accent))
	t.InactiveAccent = t.Accent
	t.Background = side(canvas)
	t.Surface = side(raised)
	t.Border = side(hairline)
	t.Text = side(textPrimary)
	t.TextMuted = side(textSecondary)
	t.FontSize = typeBody.size
	t.Radius = radiusControl
	return t
}

// windowBackground returns the background of a window before its first
// frame, in CSS: the canvas of each appearance.
func windowBackground() string {
	hex := func(c s.Color) string {
		c = c.SRGB()
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	light, dark, _ := canvas.Pair()
	return fmt.Sprintf("light-dark(%s, %s)", hex(light), hex(dark))
}

// Type.

// serifFamily sets the names of music: album, work and page titles, in
// New York, the macOS system serif. Its family name starts with a dot
// because macOS hides it from font lists; Core Text still resolves it,
// and it brings optical sizes and every weight. Should it stop resolving,
// Source Serif 4 (OFL, embedded with RegisterFont) is the candidate to
// take its place. Chinese and Japanese text falls back to Songti, a CJK
// serif, rather than to the system's sans. Windows has Sitka, a book
// serif with the medium weight of work headings, whose text size sets
// names as wide as New York does, and SimSun, its Song face, for Han
// text. On Linux it is the generic serif alone: fontconfig then sets Han
// text in its CJK serif, and in a sans when families it lacks come first
// in the list.
var serifFamily = func() string {
	switch {
	case onMac:
		return ".New York, Songti SC"
	case onWindows:
		return "Sitka Text, SimSun"
	}
	return "serif"
}()

// textStyle is one role of the type scale. look is its style bundle,
// without the tracking, which depends on the text.
type textStyle struct {
	serif      bool
	size       float32
	weight     int
	lineHeight float32 // a multiple of size
	// tracking is the letter spacing, in DIPs, of Latin text from 20 points
	// up; CJK text is never tracked.
	tracking float32
	// tabular sets figures of one width, for durations, years and formats.
	tabular bool
	look    s.Attr
}

const (
	weightRegular  = 400
	weightMedium   = 500
	weightSemibold = 600
)

var (
	typeNowPlaying   = textRole(textStyle{serif: true, size: 34, weight: weightRegular, lineHeight: 1.14, tracking: -0.45}) // the work in Now playing
	typeAlbumTitle   = textRole(textStyle{serif: true, size: 28, weight: weightRegular, lineHeight: 1.18, tracking: -0.35})
	typePageTitle    = textRole(textStyle{serif: true, size: 26, weight: weightRegular, lineHeight: 1.18, tracking: -0.3})
	typeSectionTitle = textRole(textStyle{serif: true, size: 20, weight: weightRegular, lineHeight: 1.2, tracking: -0.2}) // a row's heading on Home, and Get info's title
	typeWorkHeading  = textRole(textStyle{serif: true, size: 16, weight: weightMedium, lineHeight: 1.3})
	typeIndexName    = textRole(textStyle{serif: true, size: 15, weight: weightRegular, lineHeight: 1.3}) // a name in an index
	typeGridName     = textRole(textStyle{serif: true, size: 14, weight: weightRegular, lineHeight: 1.3})
	typeBody         = textRole(textStyle{size: 13, weight: weightRegular, lineHeight: 1.38})
	typePartHeading  = textRole(textStyle{size: 13, weight: weightSemibold, lineHeight: 1.38}) // a part of a panel, as Settings' Server or Get info's Credits, in the primary text
	typeSecondary    = textRole(textStyle{size: 12, weight: weightRegular, lineHeight: 1.35})
	typeCaption      = textRole(textStyle{size: 11, weight: weightRegular, lineHeight: 1.3})
	typeQuery        = textRole(textStyle{size: 17, weight: weightRegular, lineHeight: 1.3}) // the command palette's field

	typeBodyMedium  = typeBody.withWeight(weightMedium)
	typeBodyTabular = typeBody.tabularFigures()
)

// textRole returns t with its look.
func textRole(t textStyle) textStyle {
	attrs := []s.Attr{s.FontSize(t.size), s.FontWeight(t.weight), s.LineHeight(t.lineHeight)}
	if t.serif {
		attrs = append(attrs, s.Font(serifFamily))
	}
	if t.tabular {
		attrs = append(attrs, s.FontFeatures("tnum"))
	}
	t.look = s.Of(attrs...)
	return t
}

// tabularFigures returns the role with tabular figures.
func (t textStyle) tabularFigures() textStyle {
	t.tabular = true
	return textRole(t)
}

// withWeight returns the role in another weight.
func (t textStyle) withWeight(w int) textStyle {
	t.weight = w
	return textRole(t)
}

// text makes a text of str set in the role.
func (t textStyle) text(str string) ui.Element {
	return ui.Text(str).Style(t.style(str))
}

// textOf makes a text set in the role that follows str, its tracking
// following whether it holds CJK.
func (t textStyle) textOf(str func() string) ui.Element {
	el := ui.Text(str).Style(t.look)
	if t.tracking != 0 {
		el.Style(s.LetterSpacing(func() float32 { return t.trackingOf(str()) }))
	}
	return el
}

// style returns the role's attributes for str, as a text, a paragraph or
// ShapeText sets it.
func (t textStyle) style(str string) s.Attr {
	if tr := t.trackingOf(str); tr != 0 {
		return s.Of(t.look, s.LetterSpacing(tr))
	}
	return t.look
}

func (t textStyle) trackingOf(str string) float32 {
	if hasCJK(str) {
		return 0
	}
	return t.tracking
}

// line returns the height of a line of text set in the role.
func (t textStyle) line() float32 { return t.size * t.lineHeight }

// hasCJK reports whether str holds Chinese, Japanese or Korean text.
func hasCJK(str string) bool {
	for _, r := range str {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return true
		}
	}
	return false
}

// Shape.

const (
	radiusThumb    = 3  // small thumbnails, as in the player bar
	radiusCover    = 4  // covers
	radiusControl  = 6  // buttons, fields, sidebar entries
	radiusCheckBox = 4  // check boxes
	radiusPanel    = 10 // floating panels
)

// Cover shadow, in two layers: a near one that grounds the cover and a far,
// soft one. Offsets and blurs are in DIPs.
const (
	coverShadowNearY, coverShadowNearBlur                     = 1, 2
	coverShadowFarY, coverShadowFarBlur, coverShadowFarSpread = 6, 16, -4
)

// The shadow of the button over a cover.
const coverButtonShadowY, coverButtonShadowBlur = 1, 3

// The shadow of a floating panel.
const panelShadowY, panelShadowBlur, panelShadowSpread = 8, 24, -4

// Spacing, on a 4-DIP grid.
const (
	space1 = 4
	space2 = 8
	space3 = 12
	space4 = 16
	space5 = 20
	space6 = 24
	space8 = 32
)

// Layout.
const (
	topBarHeight    = 52
	playerBarHeight = 76
	pagePadding     = space8

	// At the narrowest, the album grid keeps two columns beside the queue
	// panel.
	windowWidth, windowHeight       = 1280, 820
	windowMinWidth, windowMinHeight = 1024, 600

	// trafficLightX and trafficLightY place the close button's top-left
	// corner so that the window buttons sit centred in the top bar's band.
	trafficLightX, trafficLightY = 20, 19

	controlHeight     = 28 // buttons, fields and sidebar entries
	fieldOutline      = 1  // a text field's outline, with the focus or not
	checkBoxSize      = 16
	checkStroke       = 2  // the width of a check box's check
	iconSize          = 16 // icons in the sidebar, the top bar, the player bar and icon buttons
	transportIconSize = 18 // previous and next
	playIconSize      = 24 // play and pause
	actionIconSize    = 13 // the icons in the album page's Play and Shuffle
	playerCoverSize   = 48
	seekBarHeight     = 3
	seekHitHeight     = space4 // the height of the seek bar and the volume slider that takes the pointer
	sliderKnobSize    = 10
	seekTimeWidth     = 40 // the elapsed and remaining times beside the seek bar
	volumeSliderWidth = 80
	errorStripHeight  = 40  // the strip above the player bar that shows a playback error
	messageWidth      = 360 // the widest line of a message in an empty page

	// The player bar's centre takes this share of the window's width,
	// within these bounds. A long track moves it right of the middle, up
	// to a track zone of playerTrackMax (playerLayout).
	playerCentrePercent              = 30
	playerCentreMin, playerCentreMax = 340, 520
	playerTrackMax                   = 520

	// The album grid: cards at least as wide as the cover size chosen
	// (Small, Medium or Large) stretch to fill each row evenly, at least
	// gridMinColumns of them.
	cardWidthSmall  = 152
	cardWidthMedium = 192
	cardWidthLarge  = 256
	gridMinColumns  = 2
	gridGapX        = 28
	gridGapY        = 32
	cardTextGap     = 10 // from the cover to the album name
	cardLineGap     = 2  // between the album name and the artists
	// cardHoverInset is how far the hover plate reaches past a card.
	cardHoverInset = space2
	// A card's name takes at most cardNameLines lines.
	cardNameLines = 2

	// The filter field at the right of a list page's top bar, which
	// narrows to filterFieldMinWidth where the bar is short of room.
	filterFieldWidth    = 200
	filterFieldMinWidth = 120
	clearButtonSize     = 20 // the button in a field that clears it
	clearIconSize       = 12

	// The album page: a sleeve column with the cover and the release facts,
	// and a programme column with the title, the credits and the tracks.
	sleeveWidth          = 300
	sleeveCoverMaxHeight = 400        // a portrait cover's tallest in the sleeve
	stackedCoverWidth    = 200        // the cover's widest when the sleeve stacks above the programme
	albumColumnGap       = 2 * space6 // between the sleeve and the programme
	programmeMeasure     = 680        // the programme's widest text
	programmeMinWidth    = 420        // narrower than this, the columns stack
	factLabelWidth       = 88         // the labels of the release facts
	creditsShown         = 6          // album artists shown before "Show all"
	composersShown       = 3          // composers named before their number stands for them
	enlargedCoverMargin  = 2 * space8 // between the enlarged cover and the window's edges

	// The track list: numbers hang in a gutter, the names of music start
	// at trackIndent, and durations line up in a column at the right.
	trackGutterWidth   = 24
	trackIndent        = trackGutterWidth + space3
	trackDurationWidth = 48
	trackRowPaddingY   = 5      // above and below a movement's text
	trackBleed         = space2 // how far a row's hover fill reaches past its text
	workGap            = space5 // between works, on each side of their hairline
	// The play glyph that takes a track number's place under the pointer,
	// its right edge trackGlyphInset in from the numbers' so that it looks
	// aligned with them.
	trackGlyphSize  = 9
	trackGlyphInset = 2

	// The indexes of composers, performers, genres and labels: names in
	// columns at least indexColumnMin wide, set on a grid of lines
	// indexLine high, each with its count at the column's right edge. A
	// long index is set in blocks as tall as the page area, read down one
	// column and then the next, like the pages of a book's index.
	indexColumnMin = 220
	indexColumnMax = 320 // a single column's widest, its counts near its names
	indexColumnGap = space8
	indexLine      = 26
	indexCountGap  = space3 // between a name and its count
	// indexRunoverIndent indents the lines of a name after its first.
	indexRunoverIndent = space4
	indexBlockGap      = 2 * indexLine
	indexMinLines      = 8 // the fewest lines in a block, however low the window

	// Home: rows of albums under their headings, smaller than the grid's.
	homeCardMinWidth = 160
	homeHeadingGap   = space4          // from a row's heading to its cards
	homeRowGap       = space8 + space4 // between rows

	// A toast says what went wrong with something the listener did, above
	// the player bar.
	toastMaxWidth = 2 * messageWidth

	// The queue panel at the window's right edge. The first entry of each
	// album shows a cover thumbnail in the gutter before the text, which
	// starts at queueIndent for every entry, the current entry's mark
	// hanging before it as on the album page.
	queueWidth          = 320
	queueThumbSize      = 36
	queueIndent         = queueThumbSize + space3
	queueGroupGap       = space4 // above a new album, a work, and a single piece after a work
	queueRemoveWidth    = 20     // the slot after the duration that shows the remove button
	queueRemoveIconSize = 12

	// The command palette: a panel near the top of the window, its field
	// over the results, which show a cover thumbnail, or an icon on a tile
	// for a person or a label, beside two lines of text.
	paletteWidth       = 600
	paletteTop         = 96     // from the window's top to the panel
	paletteBottom      = space4 // the least room between the panel and the player bar
	paletteFieldHeight = 52
	paletteThumbSize   = 36
	paletteRowPadding  = 6 // above and below a result's text
	palettePerKind     = 5 // results of each kind
	paletteNames       = 2 // names at most in a result's line, before "+N more"

	// Get info: a panel over the window, its labels in a column whose
	// right edge the values start from.
	infoWidth      = 600
	infoMargin     = 2 * space8 // the least room between the panel and the window's edges
	infoCoverSize  = 56
	infoLabelWidth = 128
	infoArtists    = 3 // album artists named in the header, before "+N more"

	// The sidebar: sidebarDefaultWidth wide until its edge is dragged, from
	// sidebarMinWidth to sidebarMaxWidth, the edge taking the pointer
	// sidebarEdgeGrip/2 to either side. However wide it is made, the page
	// area keeps the room it has beside the sidebar at its default width
	// in the smallest window, the sidebar giving way. Search stands
	// searchRowGap over the destinations.
	sidebarDefaultWidth = 216
	sidebarMinWidth     = 180
	sidebarMaxWidth     = 320
	sidebarEdgeGrip     = space2
	pageMinWidth        = windowMinWidth - sidebarDefaultWidth
	searchRowGap        = space3

	// The current cover can stand at the bottom of the sidebar, as wide as
	// its padding allows and no taller than sidebarCoverMaxAspect times that
	// width, at least sidebarCoverGap below the entries. A button on a
	// cover, shown under the pointer, moves it between the sidebar and the
	// player bar.
	sidebarCoverMaxAspect = 4.0 / 3
	sidebarCoverGap       = space4
	coverButtonSize       = 20
	coverButtonIconSize   = 12

	// Now playing: the cover and the work's text column side by side,
	// nowPlayingMargin from the edges of the view and nowPlayingGap apart,
	// the column at most nowPlayingMeasure wide and at least
	// nowPlayingTextMin. When the work is longer than the cover is high,
	// what follows its heading scrolls, fading out over nowPlayingFade at
	// its edges.
	nowPlayingMargin  = 2 * space8
	nowPlayingGap     = 2 * space8
	nowPlayingMeasure = 560
	nowPlayingTextMin = 360
	nowPlayingFade    = space6
	// The controls stand nowPlayingControlsGap under the cover: the seek
	// bar, the times under it, and nowPlayingButtonsGap lower the row of
	// buttons, which is at least nowPlayingControlsMin wide: the transport
	// in the middle, between the mode buttons and the volume, each group
	// at least as wide as the volume and space4 from the transport.
	nowPlayingControlsGap = space5
	nowPlayingButtonsGap  = space3
	nowPlayingControlsMin = 2*(controlHeight+space1+volumeSliderWidth) + 3*controlHeight + space1 + 2*space3 + 2*space4

	// The cover the system's Now Playing shows is fetched for a place this
	// many DIPs long.
	systemArtworkSize = 256
)

// The Settings window: its content area, and the column of labels whose
// right edge its fields start from. Its height holds the Server group and,
// on macOS, the Audio group under it.
const (
	settingsWidth      = 600
	settingsLabelWidth = 96
)

var settingsHeight float32 = func() float32 {
	if onMac {
		return 340
	}
	return 218
}()

// Motion. Only pointer actions animate; keyboard changes are instant and
// nothing loops. A transition always names its duration and its curve:
// MyGo's zero Animation is a spring.
var (
	// motionHoverReveal fades a hover look in and out.
	motionHoverReveal     = 120 * time.Millisecond
	motionHoverRevealEase = ui.EaseOut
	// motionOpenAlbum moves a cover from the grid to the album page.
	motionOpenAlbum     = 220 * time.Millisecond
	motionOpenAlbumEase = ui.EaseOut
	// motionNowPlaying grows Now playing out of the cover clicked, and
	// shrinks it back into the cover's place; with Reduce Motion it fades
	// in and out in as long.
	motionNowPlaying     = 300 * time.Millisecond
	motionNowPlayingEase = ui.EaseOut
	// motionCoverFadeIn fades a cover in over its placeholder once loaded.
	motionCoverFadeIn     = 180 * time.Millisecond
	motionCoverFadeInEase = ui.EaseOut
	// motionToast fades a toast in and out, and toastErrorTime is how long
	// a toast with an error shows, unless the pointer rests on it.
	motionToast     = 180 * time.Millisecond
	motionToastEase = ui.EaseOut
	toastErrorTime  = 8 * time.Second
	// indexResizeDelay coalesces continuous window-resize widths before
	// re-measuring an index.
	indexResizeDelay = 80 * time.Millisecond
)

// The transitions of controls, given with their style.
var (
	// hoverFade fades the colours and the opacity of hover looks.
	hoverFade = ui.Animate(&ui.Transition{Colors: true, Opacity: true,
		Animation: ui.Animation{Duration: motionHoverReveal, Ease: motionHoverRevealEase}})
	// toastFade fades a toast in as it comes and out as it goes.
	toastFade = ui.Animate(&ui.Transition{Opacity: true,
		Animation: ui.Animation{Duration: motionToast, Ease: motionToastEase}})
)
