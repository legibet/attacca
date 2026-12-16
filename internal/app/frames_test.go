package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Frames render named screens to PNG files without a window, at scale 2, in
// the light and the dark appearance:
//
//	ATTACCA_FRAMES="$PWD/build/frames" go test ./internal/app -run TestFrames
//	ATTACCA_FRAMES="$PWD/build/frames" go test ./internal/app -run TestFrames/shell-min
//
// write <screen>-light.png and <screen>-dark.png. Each test file adds the
// screens of its views with addFrames.

type frameScreen struct {
	name string
	// width and height are the window's size in DIPs. A height of 0 renders
	// a tall window and crops the frame to its content.
	width, height float32
	// setup returns the app and the view to render.
	setup func(t *testing.T) (*testApp, func())
	// act, if set, does what the user does before the frame is taken.
	act func(t *testing.T, a *testApp, tt *ui.Tester)
}

const frameScale = 2

// frameScreens are the screens TestFrames renders, in the order added.
var frameScreens []frameScreen

// addFrames adds screens for TestFrames to render, from the init of the
// file that has them.
func addFrames(screens ...frameScreen) {
	frameScreens = append(frameScreens, screens...)
}

func TestFrames(t *testing.T) {
	dir := os.Getenv("ATTACCA_FRAMES")
	if dir == "" {
		t.Skip("set ATTACCA_FRAMES to a directory to render frames")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sc := range frameScreens {
		t.Run(sc.name, func(t *testing.T) {
			for _, dark := range []bool{false, true} {
				img := renderScreen(t, sc, dark)
				name := sc.name + "-light.png"
				if dark {
					name = sc.name + "-dark.png"
				}
				writePNG(t, filepath.Join(dir, name), img)
			}
		})
	}
}

func renderScreen(t *testing.T, sc frameScreen, dark bool) image.Image {
	a, view := sc.setup(t)
	h := sc.height
	if h == 0 {
		h = 4000
	}
	tt := a.tester(t, view, sc.width, h, ui.TesterOptions{Dark: dark})
	tt.SetScale(frameScale)
	a.settleCovers(t, tt)
	if sc.act != nil {
		sc.act(t, a, tt)
		a.settleCovers(t, tt)
	}
	img := tt.Image()
	if sc.height == 0 {
		return cropToContent(img)
	}
	return img
}

// cropToContent crops img below its content, leaving a page's padding.
func cropToContent(img *image.RGBA) image.Image {
	b := img.Bounds()
	bg := img.RGBAAt(b.Min.X, b.Max.Y-1)
	bottom := b.Max.Y
	for ; bottom > b.Min.Y; bottom-- {
		blank := true
		for x := b.Min.X; x < b.Max.X && blank; x++ {
			blank = img.RGBAAt(x, bottom-1) == bg
		}
		if !blank {
			break
		}
	}
	return img.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Max.X, min(b.Max.Y, bottom+pagePadding*frameScale)))
}

func writePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// withTrafficLights draws where the window buttons go over view, as a
// frame has no window to show them.
func withTrafficLights(view func()) func() {
	const d, gap = 14, 9 // a button's diameter and the room between two, as macOS 26 draws them
	return func() {
		view()
		ui.Box().Style(s.Position(s.Absolute), s.Top(trafficLightY), s.Left(trafficLightX),
			s.Width(3*d+2*gap), s.Height(d)).
			IgnoreInput(true).
			Draw(func(p *ui.Painter, r ui.Rect) {
				for i, col := range []s.Color{s.Hex("#ff5f57"), s.Hex("#febc2e"), s.Hex("#28c840")} {
					p.Fill(ui.Rect{X: r.X + float32(i*(d+gap)), Y: r.Y, W: d, H: d}, col, d/2)
				}
			})
	}
}
