# /// script
# dependencies = ["numpy", "pillow", "skia-python"]
# ///
"""Draw the app icon's layers and the PNG fallback.

usage: uv run assets/icon/build.py

The icon is four sheets fanning out from beyond the lower-left corner over a
vermilion ground: cream, ink and graphite, from the lowest to the top. Each
sheet casts a soft shadow on the ones below and catches a fine light along
its cut edge; a broad light from the upper left and a fine paper grain lie
over all of them. This script draws each of the four as a layer of
assets/icon/AppIcon.icon, with its shadow in its alpha channel, so the
layers stacked give back the whole picture.

Then it writes resources/icon.png, the icon for the .icns fallback and
`mygo dev`: it compiles AppIcon.icon with actool, as `mygo build` does, and
draws the compiled icon at 1024 pixels with AppKit, so the PNG is the icon
as macOS renders it, on Apple's grid with its shadow.
"""

import math
import plistlib
import subprocess
import tempfile
from pathlib import Path

import numpy as np
import skia
from PIL import Image

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
DOC = HERE / "AppIcon.icon"
S = 1024  # the Icon Composer canvas, in pixels

# Every sheet's edge leaves the same point, out beyond the corner that the
# icon's mask rounds off, as a quadratic curve to beyond the opposite side.
PIVOT = (-40, 1080)

# Name, edge (control and end point) and fill (upper-left and lower-right
# colour), lowest first. The ground has no edge.
LAYERS = [
    ("vermilion", None, ("#C94426", "#AA341B")),
    ("cream", ((560, 760), (1100, 600)), ("#F5EFE3", "#E7DCC8")),
    ("ink", ((600, 560), (1100, 236)), ("#1F1D1A", "#12110F")),
    ("graphite", ((620, 420), (680, -60)), ("#4D4841", "#3A352F")),
]


def colour(hex_: str, alpha: float = 1) -> int:
    v = int(hex_[1:], 16)
    return skia.Color(v >> 16, (v >> 8) & 255, v & 255, round(alpha * 255))


def tone(a: str, b: str) -> skia.Shader:
    """A diagonal gradient from the upper left (a) to the lower right (b)."""
    r = S * 0.72 * math.cos(math.pi / 4)
    return skia.GradientShader.MakeLinear(
        [(S / 2 - r, S / 2 - r), (S / 2 + r, S / 2 + r)], [colour(a), colour(b)]
    )


def edge_path(edge) -> skia.Path:
    path = skia.Path()
    path.moveTo(*PIVOT)
    path.quadTo(*edge[0], *edge[1])
    return path


def region(edge) -> skia.Path:
    """The part of the plane counter-clockwise (on screen) from the edge,
    seen from the centre: the sheet, closed far outside the canvas."""
    p0, p1 = PIVOT, edge[1]
    ang = lambda p: math.atan2(p[1] - S / 2, p[0] - S / 2)

    def far(p):
        dx, dy = p[0] - S / 2, p[1] - S / 2
        n = math.hypot(dx, dy)
        return p[0] + dx / n * 1500, p[1] + dy / n * 1500

    def sweep(a):
        d = ang(p1) - a
        while d < 0:
            d += 2 * math.pi
        return d

    box = [(-3000, -3000), (4000, -3000), (4000, 4000), (-3000, 4000)]
    path = edge_path(edge)
    path.lineTo(*far(p1))
    for _, c in sorted((sweep(ang(c)), c) for c in box if sweep(ang(c)) < sweep(ang(p0))):
        path.lineTo(*c)
    path.lineTo(*far(p0))
    path.close()
    return path


def sheet(canvas: skia.Canvas, edge, fill: skia.Shader) -> None:
    """The sheet with its shadow, cast away from the sheet, and the hairline
    of light just inside its cut edge, like the bevel of thick paper."""
    (x0, y0), (x1, y1) = PIVOT, edge[1]
    n = math.hypot(x1 - x0, y1 - y0)
    out = (-(y1 - y0) / n, (x1 - x0) / n)
    shadow = skia.ImageFilters.DropShadow(out[0] * 12, out[1] * 12, 20, 20, skia.Color(6, 10, 22, round(0.38 * 255)))
    path = region(edge)
    canvas.drawPath(path, skia.Paint(AntiAlias=True, Shader=fill, ImageFilter=shadow))
    canvas.save()
    canvas.clipPath(path, doAntiAlias=True)
    lip = skia.Paint(AntiAlias=True, Style=skia.Paint.kStroke_Style, StrokeWidth=3, Color=colour("#FFFCF4", 0.10))
    canvas.drawPath(edge_path(edge), lip)
    canvas.restore()


def light(canvas: skia.Canvas) -> None:
    """A broad light from the upper left, falling off to the lower right,
    on what the layer already holds."""
    shader = skia.GradientShader.MakeRadial(
        (220, 140), 1250, [colour("#FFFAF0", 0.07), skia.Color(0, 0, 0, round(0.08 * 255))]
    )
    canvas.drawRect(skia.Rect(0, 0, S, S), skia.Paint(Shader=shader, BlendMode=skia.BlendMode.kSrcATop))


def grain_field() -> tuple[np.ndarray, np.ndarray]:
    """The random numbers of the paper grain: one per pixel, and a coarse
    33 by 33 grid, smoothly interpolated, for a faint mottle.

    The sequence is the one the approved drawing used, a linear
    congruential generator computed in doubles as JavaScript does.
    """
    g = 33
    seed = 4219.0
    values = np.empty(g * g + S * S)
    for i in range(values.size):
        seed = float((int(seed * 1103515245.0 + 12345.0) % 2**32) & 0x7FFFFFFF)
        values[i] = seed / 0x7FFFFFFF
    m = values[: g * g].reshape(g, g) - 0.5
    pixel = values[g * g :].reshape(S, S)
    t = np.arange(S) / (S / (g - 1))
    i = np.floor(t).astype(int)
    f = t - i
    rows = m[i] * (1 - f)[:, None] + m[i + 1] * f[:, None]
    mottle = rows[:, i] * (1 - f) + rows[:, i + 1] * f
    return pixel, mottle


def paper(rgba: np.ndarray, field) -> np.ndarray:
    """Fine cotton-paper grain, a little stronger on light colours."""
    pixel, mottle = field
    rgb = rgba[..., :3].astype(np.float64)
    lum = rgb.sum(-1) / 765
    noise = (pixel - 0.5) * 2 * 2.2 * (0.7 + 0.6 * lum) + mottle * 2.6
    out = rgba.copy()
    out[..., :3] = np.clip(np.rint(rgb + noise[..., None]), 0, 255)
    return out


def draw(edge, fill) -> np.ndarray:
    surface = skia.Surface(S, S)
    canvas = surface.getCanvas()
    if edge is None:
        canvas.drawRect(skia.Rect(0, 0, S, S), skia.Paint(Shader=fill))
    else:
        sheet(canvas, edge, fill)
    light(canvas)
    return surface.makeImageSnapshot().toarray(
        colorType=skia.kRGBA_8888_ColorType, alphaType=skia.kUnpremul_AlphaType
    )


def main() -> None:
    field = grain_field()
    assets = DOC / "Assets"
    for old in assets.glob("*.png"):
        old.unlink()
    for name, edge, (a, b) in LAYERS:
        rgba = paper(draw(edge, tone(a, b)), field)
        image = Image.fromarray(rgba, "RGBA")
        (image.convert("RGB") if edge is None else image).save(assets / f"{name}.png")
    render(ROOT / "resources" / "icon.png")


DRAW = """
import AppKit
let args = CommandLine.arguments
let image = Bundle(path: args[1])!.image(forResource: "AppIcon")!
let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: 1024, pixelsHigh: 1024, bitsPerSample: 8,
                           samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
                           bytesPerRow: 0, bitsPerPixel: 0)!
NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
NSAppearance(named: .aqua)!.performAsCurrentDrawingAppearance {
    image.draw(in: NSRect(x: 0, y: 0, width: 1024, height: 1024))
}
try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: args[2]))
"""


def render(out: Path) -> None:
    """Draw the icon that actool compiles from the document."""
    with tempfile.TemporaryDirectory() as tmp:
        tmp = Path(tmp)
        subprocess.run(
            ["xcrun", "actool", DOC, "--compile", tmp, "--platform", "macosx", "--target-device", "mac",
             "--minimum-deployment-target", "12.0", "--app-icon", "AppIcon",
             "--output-partial-info-plist", tmp / "partial.plist"],
            check=True, capture_output=True,
        )
        # A bundle with only the catalog: the .icns that actool writes beside
        # it stops at 256 pixels.
        res = tmp / "Icon.bundle/Contents/Resources"
        res.mkdir(parents=True)
        (tmp / "Assets.car").rename(res / "Assets.car")
        # AppKit reads a bundle's catalog only once the bundle has an identifier.
        (res.parent / "Info.plist").write_bytes(plistlib.dumps({"CFBundleIdentifier": "icon.render"}))
        subprocess.run(["swift", "-", res.parents[1], out], input=DRAW, text=True, check=True)


if __name__ == "__main__":
    main()
