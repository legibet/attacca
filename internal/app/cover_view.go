package app

import (
	"image"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/legibet/attacca/internal/library"
)

// Covers in the views. A cover shows a neutral placeholder while it loads,
// then fades in over it if the server sent it meanwhile; one ready when
// its view first showed, or read from the disk cache, shows at once. It
// has the cover radius, a hairline outline and a soft shadow, and takes
// the size of its place, a small one enlarged.
//
// Each view returns its element, which a caller styles further: a Match
// that flies it to another place (ui.Animate), and children that stand
// over the picture, as a button.

// coverScale is the pixels per DIP covers are asked for: a Retina display.
// Other displays draw them from MyGo's halved copies.
const coverScale = 2

// coverSteps are the sizes covers are asked for, in pixels on their longest
// side, so that views share copies and the server keeps few. They follow
// the places covers show at, at coverScale, as the cards of the grids and
// Home stretch from their least widths to fill a row (gridColumns):
//   - 128: thumbnails, up to 64 DIPs.
//   - 384: small cards and Home's cards.
//   - 448: medium cards in wide windows, of seven columns or more, and the
//     stacked sleeve's cover.
//   - 512: medium cards in narrower windows.
//   - 640: large cards in wide windows, of five columns or more, and a
//     square cover in the sleeve.
//   - 768: large cards in narrower windows.
//   - 1024 to 3072: a tall cover in the sleeve, Now playing and the
//     enlarged cover as the window allows.
//
// From 384 up each is at most 1.5 times the one before, so that no
// picture, as the sidebar's cover at any width, is drawn from more than
// 1.5 times its pixels.
var coverSteps = []int{128, 384, 448, 512, 640, 768, 1024, 1536, 2048, 3072}

// coverLoadMargin is how far, in DIPs, a cover outside the window or its
// scroll view counts as in view: it loads that far ahead of scrolling in,
// about a row of the grid's cards, and stays in memory that far behind.
const coverLoadMargin = 300

// coverRequest returns the size to ask for of a cover whose picture shows
// long DIPs on its longest side: the smallest of coverSteps that holds it,
// or the largest, and no more than the original's longest side where the
// library knows it, since the server sends the original for any larger
// size.
func coverRequest(cv library.Cover, long float32) int {
	px := int(long*coverScale + 0.999)
	i, _ := slices.BinarySearch(coverSteps, px)
	size := coverSteps[min(i, len(coverSteps)-1)]
	if original := max(cv.Width, cv.Height); original > 0 {
		size = min(size, original)
	}
	return size
}

// albumCell shows a cover in a grid cell side DIPs wide, as the album
// cards of the grids and Home: a cover within 5% of square is cropped to
// fill the cell, and another is shown whole, centred on the cell's bottom
// edge.
func (a *App) albumCell(cover func() library.Cover, side func() float32) ui.Element {
	return a.coverView(cover, func() ui.Size { w := side(); return ui.Size{Width: w, Height: w} },
		coverLook{radius: radiusCover, shadow: true})
}

// albumThumb shows a cover as a thumbnail side DIPs wide, as the player
// bar, the queue, the palette and Get info do, with the thumbnail radius
// and the near shadow alone.
func (a *App) albumThumb(cover func() library.Cover, side float32) ui.Element {
	return a.coverView(cover, func() ui.Size { return ui.Size{Width: side, Height: side} },
		coverLook{radius: radiusThumb})
}

// albumWhole shows a whole cover as large as fits in box, as the album
// page, the enlarged cover, the sidebar and Now playing do: its element
// takes the picture's shape, square until the size of a cover the library
// does not know is known.
func (a *App) albumWhole(cover func() library.Cover, box func() ui.Size) ui.Element {
	return a.coverView(cover, box, coverLook{radius: radiusCover, shadow: true, whole: true})
}

// coverLook is how a view shows a cover.
type coverLook struct {
	radius float32
	shadow bool // the far shadow, which thumbnails leave out
	whole  bool // the whole cover in a box of its shape, rather than a square cell
}

// coverKey is what a view asks the cache for: a cover at a size, while in
// view.
type coverKey struct {
	cover library.Cover
	size  int
	in    bool
}

// coverView shows a cover in box as look lays it out. In view, it asks for
// the cover at the size its picture shows at, and shows the copy loaded
// closest to it until that is ready; out of view, it holds nothing and
// shows the closest copy in memory, which the cache may let go. A cover
// with no ID, as of an album a refresh removed, shows the placeholder.
func (a *App) coverView(cover func() library.Cover, box func() ui.Size, look coverLook) ui.Element {
	cv := a.covers
	el := ui.Box()
	in := el.InView(ui.InViewOptions{Margin: s.Pad(coverLoadMargin)})
	shown := ui.NewSignal[*coverEntry](nil) // the copy drawn, nil for the placeholder
	fadeIn := ui.Animation{Duration: motionCoverFadeIn, Ease: motionCoverFadeInEase, NonMotion: true}
	fade := ui.NewAnimated(1, fadeIn)
	// dims is the original's size in pixels, or the copy's where the
	// library does not know it.
	dims := ui.NewMemo(func() image.Point {
		if c := cover(); c.Width > 0 && c.Height > 0 {
			return image.Pt(c.Width, c.Height)
		}
		if e := shown.Get(); e != nil {
			return image.Pt(e.width, e.height)
		}
		return image.Point{}
	})
	size := ui.NewMemo(func() ui.Size {
		if look.whole {
			return wholeSize(dims.Get(), box())
		}
		return box()
	})

	// A cover fades in over its placeholder only when the placeholder
	// showed and the server sent the cover since: one read from the disk
	// cache decodes within a frame or two, and a sharper copy replacing
	// a smaller one swaps at once.
	waiting := false
	showCopy := func(e *coverEntry) {
		switch {
		case e == nil:
			waiting = true
		case waiting:
			waiting = false
			if e.served {
				fade.Jump(0)
				fade.Animate(1, fadeIn)
			}
		}
		shown.Set(e)
	}
	ui.Watch(func() coverKey {
		c := cover()
		return coverKey{cover: c, size: coverRequest(c, shownLong(c.Width, c.Height, box(), look.whole)), in: in.Get()}
	}, func(k, _ coverKey) {
		switch {
		case k.cover.ID == "":
			showCopy(nil)
		case !k.in:
			showCopy(cv.lookup(k.cover, k.size))
		default:
			e, changed := cv.request(k.cover, k.size)
			ui.OnCleanup(func() { cv.release(e) })
			ui.Watch(func() *coverEntry {
				changed.Get()
				return cv.lookup(k.cover, k.size)
			}, func(e, _ *coverEntry) {
				if e != nil {
					cv.show(e)
					ui.OnCleanup(func() { cv.hide(e) })
				}
				showCopy(e)
			})
		}
	})

	ui.Effect(func() {
		shown.Get()
		dims.Get()
		fade.Get()
		el.Repaint()
	})
	return el.Style(s.NoShrink(true),
		s.Width(func() float32 { return size.Get().Width }),
		s.Height(func() float32 { return size.Get().Height })).
		Draw(func(p *ui.Painter, r ui.Rect) {
			drawCover(p, r, shown.Peek(), dims.Peek(), look, fade.Peek())
		})
}

// shownLong returns the longest side, in DIPs, of a picture of w×h pixels
// in box: whole and as large as fits, or filling a square cell, cropped,
// when it is within 5% of square. A picture of unknown size counts as
// square.
func shownLong(w, h int, box ui.Size, whole bool) float32 {
	if w <= 0 || h <= 0 {
		w, h = 1, 1
	}
	fw, fh := float32(w), float32(h)
	k := min(box.Width/fw, box.Height/fh)
	if !whole && cropsToSquare(w, h) {
		k = max(box.Width/fw, box.Height/fh)
	}
	return max(fw, fh) * k
}

// wholeSize returns the size a whole picture of dims pixels shows at in
// box: as large as fits. A picture of unknown size takes a square.
func wholeSize(dims image.Point, box ui.Size) ui.Size {
	if dims.X <= 0 || dims.Y <= 0 {
		side := min(box.Width, box.Height)
		return ui.Size{Width: side, Height: side}
	}
	w, h := float32(dims.X), float32(dims.Y)
	k := min(box.Width/w, box.Height/h)
	return ui.Size{Width: w * k, Height: h * k}
}

// cropsToSquare reports whether a picture of w×h pixels is within 5% of
// square, so that a square cell crops it rather than showing it whole.
func cropsToSquare(w, h int) bool {
	return float32(max(w, h)) <= 1.05*float32(min(w, h))
}

// coverRect returns where a cover of w×h pixels shows in the cell r,
// centred on the cell's bottom edge: as large as the cell allows, cropped
// to a square when it is within 5% of square and whole otherwise.
func coverRect(r ui.Rect, w, h int) ui.Rect {
	fw, fh := float32(w), float32(h)
	if cropsToSquare(w, h) {
		fw = min(fw, fh)
		fh = fw
	}
	k := min(r.W/fw, r.H/fh)
	dw, dh := fw*k, fh*k
	return ui.Rect{X: r.X + (r.W-dw)/2, Y: r.Y + r.H - dh, W: dw, H: dh}
}

// sourceRect returns the part of a bitmap of w×h pixels that a cell shows:
// its centred square when the cell crops it, else all of it.
func sourceRect(w, h int, crop bool) ui.Rect {
	if !crop {
		return ui.Rect{}
	}
	side := min(w, h)
	return ui.Rect{X: float32(w-side) / 2, Y: float32(h-side) / 2, W: float32(side), H: float32(side)}
}

// drawCover paints the copy e of a cover of dims pixels in r, at alpha
// over its placeholder, or the placeholder in the cover's shape while no
// copy is in memory.
func drawCover(p *ui.Painter, r ui.Rect, e *coverEntry, dims image.Point, look coverLook, alpha float32) {
	rect := r
	if !look.whole && dims.X > 0 && dims.Y > 0 {
		rect = coverRect(r, dims.X, dims.Y)
	}
	rect = snapRect(rect, p.Scale())
	if e == nil || e.bitmap == nil {
		p.Fill(rect, coverPlaceholder, look.radius)
		return
	}
	var tint s.Color
	if alpha < 1 {
		p.Fill(rect, coverPlaceholder, look.radius)
		tint = s.RGBA(255, 255, 255, alpha)
	}
	p.Shadow(rect, look.radius, 0, coverShadowNearY, coverShadowNearBlur, 0, coverShadowNear.Alpha(alpha))
	if look.shadow {
		p.Shadow(rect, look.radius, 0, coverShadowFarY, coverShadowFarBlur, coverShadowFarSpread, coverShadowFar.Alpha(alpha))
	}
	src := ui.Rect{}
	if !look.whole {
		src = sourceRect(e.width, e.height, cropsToSquare(dims.X, dims.Y))
	}
	p.Clip(rect, look.radius, func() {
		p.ImageRegion(e.bitmap, src, rect, ui.ImageOptions{Tint: tint})
	})
	p.Border(rect, coverOutline.Alpha(alpha), 1/p.Scale(), look.radius)
}

// snapRect moves the edges of r to the nearest device pixels, so that an
// outline one pixel wide stays crisp.
func snapRect(r ui.Rect, scale float32) ui.Rect {
	snap := func(v float32) float32 { return float32(int(v*scale+0.5)) / scale }
	x0, y0, x1, y1 := snap(r.X), snap(r.Y), snap(r.X+r.W), snap(r.Y+r.H)
	return ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}
