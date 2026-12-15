package sdlgpu

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"sort"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/golang/freetype/truetype"
	"github.com/sixnineone/meui/graphics"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Renderer adapts the SDL GPU pipelines to graphics.Device. Draw calls are
// recorded into a frame and submitted together by Present.
type Renderer struct {
	d      *Device
	window unsafe.Pointer
	width  float32
	height float32

	rectP, sdfP, textP *Pipeline
	// Clip-plane pipeline variants (created lazily on first
	// path-clipped rect/text draw).
	rectClipP, textClipP   *Pipeline
	rectClipVS, rectClipFS *Shader
	textClipVS, textClipFS *Shader
	clipVariantFailed      bool
	whiteTex               *Texture // bound to all 8 sdf8 sampler slots
	rectVS, rectFS         *Shader
	sdfVS, sdfFS           *Shader
	textVS, textFS         *Shader
	sampler                *Sampler

	clear [4]float32
	cmds  []frameCmd

	// Path-clip planes (sdf8): registered into clipTable as clips are
	// established during recording; each SDF quad stamps its
	// (base,count) range. Table resets per Present; the shader caps
	// at 24 planes total.
	clipTable      [][3]float32
	clipBase       int
	clipCount      int
	clipPlanesLive bool

	m         graphics.Matrix
	clip      graphics.Rect
	hasClip   bool
	saveStack []savedState
	clipDepth int
}

type savedState struct {
	m         graphics.Matrix
	clip      graphics.Rect
	hasClip   bool
	depth     int
	clipBase  int
	clipCount int
}

type cmdKind uint8

const (
	cmdRect cmdKind = iota
	cmdSDF
	cmdTex
)

type frameCmd struct {
	kind   cmdKind
	x, y   float32
	w, h   float32
	radius float32
	color  [4]float32
	tex    *Texture
	// Clip state stamped at record time (device space).
	clipMinX, clipMinY, clipMaxX, clipMaxY float32
	clipBase, clipCount                    int
	// Colour-matrix filter for textured draws (text.frag hasMatrix):
	// the shader transforms texels; tint stays unfiltered then.
	matrix    [20]float32
	hasMatrix bool
}

// NewRenderer creates the device, claims the window and builds the three
// pipelines used by the Canvas adapter.
func NewRenderer(window unsafe.Pointer, width, height int) (*Renderer, error) {
	if window == nil {
		return nil, errors.New("sdlgpu: nil window")
	}
	d, err := New(false)
	if err != nil {
		return nil, err
	}
	if err := d.Claim(window); err != nil {
		d.Close()
		return nil, err
	}
	return NewRendererForDevice(d, window, width, height)
}

// NewRendererForDevice builds a renderer against an already-claimed device and
// window. The caller owns the device lifetime.
func NewRendererForDevice(d *Device, window unsafe.Pointer, width, height int) (*Renderer, error) {
	// This renderer rasterises shaped complex scripts into textures.
	graphics.SetShapedTextSupport(true)
	r := &Renderer{d: d, window: window, width: float32(width), height: float32(height), m: graphics.NewMatrix(), clear: [4]float32{0, 0, 0, 1}}
	_ = d
	var err error
	if r.rectVS, err = d.CreateShaderFromLibrary(shaderStageVertex, "rect.vert", 0, 1); err != nil {
		return nil, err
	}
	if r.rectFS, err = d.CreateShaderFromLibrary(shaderStageFragment, "rect.frag", 0, 1); err != nil {
		return nil, err
	}
	if r.sdfVS, err = d.CreateShaderFromLibrary(shaderStageVertex, "sdf.vert", 0, 1); err != nil {
		return nil, err
	}
	if r.sdfFS, err = d.CreateShaderFromLibrary(shaderStageFragment, "sdf8.frag", 8, 1); err != nil {
		return nil, err
	}
	if r.textVS, err = d.CreateShaderFromLibrary(shaderStageVertex, "text.vert", 0, 1); err != nil {
		return nil, err
	}
	if r.textFS, err = d.CreateShaderFromLibrary(shaderStageFragment, "text.frag", 1, 1); err != nil {
		return nil, err
	}
	if r.rectP, err = d.CreateRectPipeline(r.rectVS, r.rectFS, window); err != nil {
		return nil, err
	}
	if r.sdfP, err = d.CreateSDFPipeline(r.sdfVS, r.sdfFS, window); err != nil {
		return nil, err
	}
	if r.textP, err = d.CreateTextPipeline(r.textVS, r.textFS, window); err != nil {
		return nil, err
	}
	if r.sampler, err = d.CreateNearestSampler(); err != nil {
		return nil, err
	}
	// sdf8 declares 8 texture bindings; Vulkan requires valid
	// descriptors at draw time even for slots the batch never samples
	// (shape modes). One shared 1x1 white texture fills them.
	if r.whiteTex, err = d.CreateTexture2D(1, 1); err != nil {
		return nil, err
	}
	if err := d.UploadRGBA(r.whiteTex, []byte{255, 255, 255, 255}); err != nil {
		return nil, err
	}
	return r, nil
}

// rectClipPipeline lazily builds the rectclip pipeline variant
// (planes for rect draws). Failure latches off (scissor-only fallback).
func (r *Renderer) rectClipPipeline() *Pipeline {
	if r.rectClipP != nil {
		return r.rectClipP
	}
	if r.clipVariantFailed {
		return nil
	}
	vs, err1 := r.d.CreateShaderFromLibrary(shaderStageVertex, "rectclip.vert", 0, 1)
	fs, err2 := r.d.CreateShaderFromLibrary(shaderStageFragment, "rectclip.frag", 0, 1)
	if err1 != nil || err2 != nil {
		r.clipVariantFailed = true
		return nil
	}
	pl, err := r.d.CreateRectClipPipeline(vs, fs, r.window)
	if err != nil {
		r.clipVariantFailed = true
		return nil
	}
	r.rectClipVS, r.rectClipFS, r.rectClipP = vs, fs, pl
	return pl
}

// textClipPipeline lazily builds the textclip pipeline variant.
func (r *Renderer) textClipPipeline() *Pipeline {
	if r.textClipP != nil {
		return r.textClipP
	}
	if r.clipVariantFailed {
		return nil
	}
	vs, err1 := r.d.CreateShaderFromLibrary(shaderStageVertex, "textclip.vert", 0, 1)
	fs, err2 := r.d.CreateShaderFromLibrary(shaderStageFragment, "textclip.frag", 1, 1)
	if err1 != nil || err2 != nil {
		r.clipVariantFailed = true
		return nil
	}
	pl, err := r.d.CreateTextClipPipeline(vs, fs, r.window)
	if err != nil {
		r.clipVariantFailed = true
		return nil
	}
	r.textClipVS, r.textClipFS, r.textClipP = vs, fs, pl
	return pl
}

func (r *Renderer) Close() {
	if r == nil {
		return
	}
	if r.d != nil {
		if r.rectP != nil {
			r.d.ReleasePipeline(r.rectP)
		}
		if r.sdfP != nil {
			r.d.ReleasePipeline(r.sdfP)
		}
		if r.textP != nil {
			r.d.ReleasePipeline(r.textP)
		}
		if r.rectVS != nil {
			r.d.ReleaseShader(r.rectVS)
		}
		if r.rectFS != nil {
			r.d.ReleaseShader(r.rectFS)
		}
		if r.sdfVS != nil {
			r.d.ReleaseShader(r.sdfVS)
		}
		if r.sdfFS != nil {
			r.d.ReleaseShader(r.sdfFS)
		}
		if r.textVS != nil {
			r.d.ReleaseShader(r.textVS)
		}
		if r.textFS != nil {
			r.d.ReleaseShader(r.textFS)
		}
		if r.rectClipP != nil {
			r.d.ReleasePipeline(r.rectClipP)
		}
		if r.textClipP != nil {
			r.d.ReleasePipeline(r.textClipP)
		}
		for _, sh := range []*Shader{r.rectClipVS, r.rectClipFS, r.textClipVS, r.textClipFS} {
			if sh != nil {
				r.d.ReleaseShader(sh)
			}
		}
		if r.sampler != nil {
			r.d.ReleaseSampler(r.sampler)
		}
		if r.whiteTex != nil {
			r.d.ReleaseTexture(r.whiteTex)
		}
		r.d.ReleaseWindow(r.window)
		r.d.Close()
	}
}

func (r *Renderer) Width() float32  { return r.width }
func (r *Renderer) Height() float32 { return r.height }

func (r *Renderer) Clear(col uint32) {
	r.clear = colorToRGBA(graphics.Color(col), 1)
	r.cmds = r.cmds[:0]
}
func (r *Renderer) ClearWithViewport(col uint32, x, y, w, h int32) { r.Clear(col) }

func (r *Renderer) Save() int {
	r.saveStack = append(r.saveStack, savedState{m: r.m, clip: r.clip, hasClip: r.hasClip, depth: r.clipDepth, clipBase: r.clipBase, clipCount: r.clipCount})
	r.clipDepth++
	return len(r.saveStack)
}
func (r *Renderer) Restore() {
	if len(r.saveStack) == 0 {
		return
	}
	s := r.saveStack[len(r.saveStack)-1]
	r.saveStack = r.saveStack[:len(r.saveStack)-1]
	r.m, r.clip, r.hasClip, r.clipDepth = s.m, s.clip, s.hasClip, s.depth
	r.clipBase, r.clipCount = s.clipBase, s.clipCount
}
func (r *Renderer) RestoreToCount(n int) {
	for len(r.saveStack) > n {
		r.Restore()
	}
}
func (r *Renderer) Translate(dx, dy float32) {
	r.m[2] += r.m[0]*dx + r.m[1]*dy
	r.m[5] += r.m[3]*dx + r.m[4]*dy
}
func (r *Renderer) Scale(sx, sy float32) {
	r.m[0] *= sx
	r.m[1] *= sy
	r.m[3] *= sx
	r.m[4] *= sy
}
func (r *Renderer) Rotate(deg float32)         {}
func (r *Renderer) Skew(kx, ky float32)        {}
func (r *Renderer) GetMatrix() graphics.Matrix { return r.m }

func (r *Renderer) transformPt(x, y float32) (float32, float32) {
	return r.m[0]*x + r.m[1]*y + r.m[2], r.m[3]*x + r.m[4]*y + r.m[5]
}
func (r *Renderer) TransformRect(x, y, w, h float32) (float32, float32, float32, float32) {
	x0, y0 := r.transformPt(x, y)
	x1, y1 := r.transformPt(x+w, y+h)
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	return x0, y0, x1 - x0, y1 - y0
}
func (r *Renderer) ClipRect(rect graphics.Rect) {
	x, y, w, h := r.TransformRect(rect.X, rect.Y, rect.Width, rect.Height)
	c := graphics.Rect{X: x, Y: y, Width: w, Height: h}
	if !r.hasClip {
		r.clip, r.hasClip = c, true
		return
	}
	r.clip = intersect(r.clip, c)
}

// ClipPath establishes a convex path clip as half-planes for the sdf8
// fragment shader (RENDER-4): the path is flattened in device space,
// hull-reduced, and its edge planes registered into clipTable; SDF
// quads recorded afterwards stamp the (base,count) range. fragPos in
// the shader is (x, H-y) (bottom-up), so planes are built in that
// space. Non-convex paths clip to their convex hull (superset edges
// are nudged outward by hull slack via the hull of the flattened
// curve — matching the GL backend's convention). Returns false for
// degenerate or >24-plane clips (caller falls back to no path clip).
func (r *Renderer) ClipPath(path *graphics.Path) bool {
	if path == nil {
		return false
	}
	pts := flattenPathDevice(path, r.transformPt)
	if len(pts) < 3 {
		return false
	}
	// To fragPos space (y-up): shader tests dot(n, fragPos)+d >= 0.
	H := r.height
	for i := range pts {
		pts[i].Y = H - pts[i].Y
	}
	planes := convexPlanes(pts, 24)
	if planes == nil {
		return false
	}
	if len(r.clipTable)+len(planes) > 24 {
		return false // shader plane budget for the whole frame
	}
	r.clipBase = len(r.clipTable)
	r.clipCount = len(planes)
	r.clipTable = append(r.clipTable, planes...)
	r.clipPlanesLive = true
	return true
}

// flattenPathDevice flattens seam path ops to device-space points
// (transform applied per point; curves subdivided adaptively-ish
// with fixed 24 steps per curve — clip accuracy only).
func flattenPathDevice(path *graphics.Path, tf func(x, y float32) (float32, float32)) []graphics.Point {
	var pts []graphics.Point
	var cur graphics.Point
	emit := func(x, y float32) {
		dx, dy := tf(x, y)
		pts = append(pts, graphics.Point{X: dx, Y: dy})
	}
	for _, op := range path.Ops() {
		switch op.Kind {
		case graphics.PathMoveTo:
			emit(op.P0.X, op.P0.Y)
			cur = op.P0
		case graphics.PathLineTo:
			emit(op.P0.X, op.P0.Y)
			cur = op.P0
		case graphics.PathQuadTo:
			for s := 1; s <= 24; s++ {
				t := float32(s) / 24
				mt := 1 - t
				emit(mt*mt*cur.X+2*mt*t*op.P0.X+t*t*op.P1.X,
					mt*mt*cur.Y+2*mt*t*op.P0.Y+t*t*op.P1.Y)
			}
			cur = op.P1
		case graphics.PathCubicTo:
			for s := 1; s <= 24; s++ {
				t := float32(s) / 24
				mt := 1 - t
				emit(mt*mt*mt*cur.X+3*mt*mt*t*op.P0.X+3*mt*t*t*op.P1.X+t*t*t*op.P2.X,
					mt*mt*mt*cur.Y+3*mt*mt*t*op.P0.Y+3*mt*t*t*op.P1.Y+t*t*t*op.P2.Y)
			}
			cur = op.P2
		case graphics.PathClose:
			if len(pts) > 0 {
				pts = append(pts, pts[0])
			}
		}
	}
	return pts
}

// convexPlanes returns inward half-planes (nx,ny,d) for the convex
// hull of pts (already in shader fragPos space), or nil when the
// hull is degenerate or exceeds maxPlanes.
func convexPlanes(pts []graphics.Point, maxPlanes int) [][3]float32 {
	hull := monotoneHull(pts)
	if len(hull) < 3 || len(hull) > maxPlanes {
		return nil
	}
	// Hull from monotone chain is CCW (or CW if input flipped);
	// compute signed area to orient normals inward.
	var area float64
	for i := range hull {
		j := (i + 1) % len(hull)
		area += float64(hull[i].X)*float64(hull[j].Y) - float64(hull[j].X)*float64(hull[i].Y)
	}
	if area == 0 {
		return nil
	}
	ccw := area > 0
	planes := make([][3]float32, 0, len(hull))
	for i := range hull {
		a := hull[i]
		b := hull[(i+1)%len(hull)]
		dx, dy := b.X-a.X, b.Y-a.Y
		l := float32(math.Hypot(float64(dx), float64(dy)))
		if l < 1e-6 {
			continue
		}
		var nx, ny float32
		if ccw {
			nx, ny = -dy/l, dx/l
		} else {
			nx, ny = dy/l, -dx/l
		}
		planes = append(planes, [3]float32{nx, ny, -(nx*a.X + ny*a.Y)})
	}
	if len(planes) < 3 {
		return nil
	}
	return planes
}

// monotoneHull is Andrew's monotone chain over pts (any winding),
// returning hull points without the duplicated endpoint.
func monotoneHull(pts []graphics.Point) []graphics.Point {
	if len(pts) < 3 {
		return nil
	}
	sorted := make([]graphics.Point, len(pts))
	copy(sorted, pts)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].X != sorted[j].X {
			return sorted[i].X < sorted[j].X
		}
		return sorted[i].Y < sorted[j].Y
	})
	cross := func(o, a, b graphics.Point) float64 {
		return float64(a.X-o.X)*float64(b.Y-o.Y) - float64(a.Y-o.Y)*float64(b.X-o.X)
	}
	lower := make([]graphics.Point, 0, len(sorted))
	for _, p := range sorted {
		for len(lower) >= 2 && cross(lower[len(lower)-2], lower[len(lower)-1], p) <= 0 {
			lower = lower[:len(lower)-1]
		}
		lower = append(lower, p)
	}
	upper := make([]graphics.Point, 0, len(sorted))
	for i := len(sorted) - 1; i >= 0; i-- {
		p := sorted[i]
		for len(upper) >= 2 && cross(upper[len(upper)-2], upper[len(upper)-1], p) <= 0 {
			upper = upper[:len(upper)-1]
		}
		upper = append(upper, p)
	}
	// Concatenate without endpoints (repeated).
	return append(lower[:len(lower)-1], upper[:len(upper)-1]...)
}
func (r *Renderer) ResetClip() {
	r.hasClip = false
	r.clipBase, r.clipCount = 0, 0
}
func (r *Renderer) ClipDepth() int { return r.clipDepth }
func (r *Renderer) ClipBounds() graphics.Rect {
	if r.hasClip {
		return r.clip
	}
	return graphics.Rect{Width: r.width, Height: r.height}
}
func (r *Renderer) IsClipEmpty() bool { return r.hasClip && (r.clip.Width <= 0 || r.clip.Height <= 0) }
func (r *Renderer) QuickRejectRect(rect graphics.Rect) bool {
	x, y, w, h := r.TransformRect(rect.X, rect.Y, rect.Width, rect.Height)
	if r.hasClip {
		return !graphics.Rect{X: x, Y: y, Width: w, Height: h}.Intersects(r.clip)
	}
	return x+w < 0 || y+h < 0 || x > r.width || y > r.height
}

func (r *Renderer) addRect(x, y, w, h float32, p *graphics.Paint) {
	if w <= 0 || h <= 0 {
		return
	}
	x, y, w, h = r.TransformRect(x, y, w, h)
	base, count := r.clipBase, r.clipCount
	if p != nil && p.Style() != 0 && p.StrokeWidth() > 0 {
		sw := p.StrokeWidth()
		r.cmds = append(r.cmds, frameCmd{kind: cmdRect, x: x, y: y, w: w, h: sw, color: paintRGBA(p), clipBase: base, clipCount: count})
		r.cmds = append(r.cmds, frameCmd{kind: cmdRect, x: x, y: y + h - sw, w: w, h: sw, color: paintRGBA(p), clipBase: base, clipCount: count})
		r.cmds = append(r.cmds, frameCmd{kind: cmdRect, x: x, y: y, w: sw, h: h, color: paintRGBA(p), clipBase: base, clipCount: count})
		r.cmds = append(r.cmds, frameCmd{kind: cmdRect, x: x + w - sw, y: y, w: sw, h: h, color: paintRGBA(p), clipBase: base, clipCount: count})
		return
	}
	r.cmds = append(r.cmds, frameCmd{kind: cmdRect, x: x, y: y, w: w, h: h, color: paintRGBA(p), clipBase: base, clipCount: count})
}

func (r *Renderer) addSDF(x, y, w, h, radius float32, p *graphics.Paint) {
	if w <= 0 || h <= 0 {
		return
	}
	x, y, w, h = r.TransformRect(x, y, w, h)
	cmd := frameCmd{kind: cmdSDF, x: x, y: y, w: w, h: h, radius: radius, color: paintRGBA(p),
		clipBase: r.clipBase, clipCount: r.clipCount}
	if r.hasClip {
		cmd.clipMinX, cmd.clipMinY = r.clip.X, r.clip.Y
		cmd.clipMaxX, cmd.clipMaxY = r.clip.X+r.clip.Width, r.clip.Y+r.clip.Height
	} else {
		cmd.clipMaxX, cmd.clipMaxY = r.width, r.height
	}
	r.cmds = append(r.cmds, cmd)
}

func (r *Renderer) DrawRect(x, y, w, h float32, p *graphics.Paint) { r.addRect(x, y, w, h, p) }
func (r *Renderer) DrawRoundedRect(rect graphics.Rect, rx, ry float32, p *graphics.Paint) {
	radius := rx
	if ry < radius {
		radius = ry
	}
	r.addSDF(rect.X, rect.Y, rect.Width, rect.Height, radius, p)
}
func (r *Renderer) DrawCircle(cx, cy, rad float32, p *graphics.Paint) {
	r.addSDF(cx-rad, cy-rad, rad*2, rad*2, rad, p)
}
func (r *Renderer) DrawOval(x, y, w, h float32, p *graphics.Paint) {
	rad := w / 2
	if h/2 < rad {
		rad = h / 2
	}
	r.addSDF(x, y, w, h, rad, p)
}
func (r *Renderer) DrawArc(x, y, w, h, start, sweep float32, p *graphics.Paint) {
	r.DrawOval(x, y, w, h, p)
}
func (r *Renderer) DrawLine(x1, y1, x2, y2 float32, p *graphics.Paint) {
	sw := float32(1)
	if p != nil && p.StrokeWidth() > 0 {
		sw = p.StrokeWidth()
	}
	if x1 == x2 {
		r.addRect(x1-sw/2, minf(y1, y2), sw, absf(y2-y1), p)
		return
	}
	if y1 == y2 {
		r.addRect(minf(x1, x2), y1-sw/2, absf(x2-x1), sw, p)
		return
	}
	// Non-axis lines use their bounding box until path rendering lands.
	r.addRect(minf(x1, x2), minf(y1, y2), absf(x2-x1), absf(y2-y1), p)
}
func (r *Renderer) DrawDashedLine(x1, y1, x2, y2 float32, dash []float32, phase float32, p *graphics.Paint) {
	r.DrawLine(x1, y1, x2, y2, p)
}
func (r *Renderer) DrawPath(path *graphics.Path, p *graphics.Paint) {}

// stampTexClip fills a cmdTex's clip rect (device space) and colour
// matrix from the paint, returning the unfiltered tint (the shader
// applies the matrix to texels; pre-filtering the tint would double
// the filter). Glyph coverage is unaffected by the matrix path for
// the common grayscale-equivalent filters.
func (r *Renderer) stampTexClip(c *frameCmd, p *graphics.Paint) {
	if r.hasClip {
		c.clipMinX, c.clipMinY = r.clip.X, r.clip.Y
		c.clipMaxX, c.clipMaxY = r.clip.X+r.clip.Width, r.clip.Y+r.clip.Height
	} else {
		c.clipMaxX, c.clipMaxY = r.width, r.height
	}
	c.clipBase, c.clipCount = r.clipBase, r.clipCount
	if p != nil && p.HasColorMatrix() {
		c.matrix = p.ColorMatrix()
		c.hasMatrix = true
	}
}

func rawTint(p *graphics.Paint) [4]float32 {
	if p == nil {
		return [4]float32{1, 1, 1, 1}
	}
	a := float32(1)
	if p.GlobalAlpha() >= 0 {
		a = p.GlobalAlpha()
	}
	return colorToRGBA(p.Color(), a)
}

func (r *Renderer) DrawImage(img *graphics.Image, rect graphics.Rect, p *graphics.Paint) {
	if img == nil || img.Width() <= 0 || img.Height() <= 0 {
		return
	}
	tex, err := r.imageTexture(img)
	if err != nil {
		return
	}
	x, y, w, h := r.TransformRect(rect.X, rect.Y, rect.Width, rect.Height)
	cmd := frameCmd{kind: cmdTex, x: x, y: y, w: w, h: h, tex: tex, color: rawTint(p)}
	r.stampTexClip(&cmd, p)
	r.cmds = append(r.cmds, cmd)
}
func (r *Renderer) DrawText(text string, x, y float32, f graphics.Font, p *graphics.Paint) {
	r.drawText(text, x, y, f, p)
}
func (r *Renderer) DrawSimpleString(text string, x, y float32, f graphics.Font, p *graphics.Paint) {
	r.drawText(text, x, y, f, p)
}
func (r *Renderer) DropShadow(rect graphics.Rect, p *graphics.Paint, dx, dy, radius float32) {
	c := paintRGBA(p)
	c[3] *= 0.35
	r.cmds = append(r.cmds, frameCmd{kind: cmdRect, x: rect.X + dx, y: rect.Y + dy, w: rect.Width, h: rect.Height, color: c})
}

// RenderOffscreen records draw() into a sub-renderer sharing this
// device, presents it into a fresh texture, downloads the pixels and
// returns them as an Image. This is the SDL GPU counterpart of the
// GL backend's FBO offscreen path (widget caches, screenshots).
func (r *Renderer) RenderOffscreen(width, height int, draw func(*graphics.Canvas)) (*graphics.Image, error) {
	if r == nil || r.d == nil || width <= 0 || height <= 0 {
		return nil, errors.New("sdlgpu: invalid offscreen request")
	}
	// Pipelines are bound to the swapchain format; the offscreen
	// target must match it or draws silently vanish.
	format := uint32(4)
	if f := sdlGetSwapchainFormat(r.d.handle, r.window); f > 0 {
		format = uint32(f)
	}
	tex, err := r.d.CreateRenderTargetTextureFormat(uint32(width), uint32(height), format)
	if err != nil {
		return nil, err
	}
	defer r.d.ReleaseTexture(tex)
	// Sub-renderer over the same device/pipelines (no window claim).
	sub := &Renderer{
		d: r.d, window: r.window,
		width: float32(width), height: float32(height),
		rectP: r.rectP, sdfP: r.sdfP, textP: r.textP,
		rectVS: r.rectVS, rectFS: r.rectFS,
		sdfVS: r.sdfVS, sdfFS: r.sdfFS,
		textVS: r.textVS, textFS: r.textFS,
		sampler: r.sampler, whiteTex: r.whiteTex,
		clear: [4]float32{0, 0, 0, 0},
		m:     graphics.NewMatrix(),
	}
	if draw != nil {
		draw(graphics.NewCanvas(sub))
	}
	cmd := sdlAcquireGPUCommandBuffer(r.d.handle)
	if cmd == nil {
		return nil, fmt.Errorf("sdlgpu: offscreen cmd: %s", errorString())
	}
	target := colorTarget{texture: tex.handle, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{0, 0, 0, 0}}
	if err := sub.presentInto(cmd, &target, uint32(width), uint32(height)); err != nil {
		return nil, err
	}
	rgba, err := r.d.DownloadRGBA(tex)
	if err != nil {
		return nil, err
	}
	// Download is top-row-first in SDL texture space; our Image is
	// also top-row-first (graphics.NewImage expects ARGB top-down? —
	// the GL offscreen readback flips because GL FBOs are bottom-up;
	// SDL textures are top-down, matching Image directly).
	pix := make([]uint32, width*height)
	for i := 0; i < width*height; i++ {
		c := rgba[i*4 : i*4+4]
		if format == 12 { // B8G8R8A8 swapchain format: download bytes are BGRA
			pix[i] = uint32(c[3])<<24 | uint32(c[2])<<16 | uint32(c[1])<<8 | uint32(c[0])
		} else {
			pix[i] = uint32(c[3])<<24 | uint32(c[0])<<16 | uint32(c[1])<<8 | uint32(c[2])
		}
	}
	return graphics.NewImage(pix, int32(width), int32(height)), nil
}

// FrameStats mirrors meui-render-gl's counters (swap-read per
// second by the shim when MEUI_FRAME_STATS=1). Primitives counts
// submitted vertices; DrawCalls counts SDL draw submissions.
type FrameStats struct {
	Primitives   int64
	DrawCalls    int64
	Flushes      int64
	SubmitMicros int64
}

var (
	statPrimitives  atomic.Int64
	statDrawCalls   atomic.Int64
	statFlushes     atomic.Int64
	statSubmitNanos atomic.Int64
)

// GetFrameStats swaps out the accumulated counters (render-gl parity).
func GetFrameStats() FrameStats {
	return FrameStats{
		Primitives:   statPrimitives.Swap(0),
		DrawCalls:    statDrawCalls.Swap(0),
		Flushes:      statFlushes.Swap(0),
		SubmitMicros: statSubmitNanos.Swap(0) / 1000,
	}
}

func (r *Renderer) drawText(text string, x, y float32, f graphics.Font, p *graphics.Paint) {
	if text == "" || f == nil || f.Font() == nil {
		return
	}
	tex, tw, th, err := r.textTexture(text, f, paintRGBA(p))
	if err != nil {
		return
	}
	cmd := frameCmd{kind: cmdTex, x: x, y: y, w: float32(tw), h: float32(th), tex: tex, color: rawTint(p)}
	r.stampTexClip(&cmd, p)
	r.cmds = append(r.cmds, cmd)
}

func (r *Renderer) textTexture(text string, f graphics.Font, col [4]float32) (*Texture, int, int, error) {
	if f != nil {
		f = f.ForText(text)
	}
	if img, ok := graphics.RenderShapedText(text, f, 0xFFFFFFFF); ok {
		w, h := img.Rect.Dx(), img.Rect.Dy()
		tex, err := r.d.CreateTexture2D(uint32(w), uint32(h))
		if err != nil {
			return nil, 0, 0, err
		}
		if err := r.d.UploadRGBA(tex, img.Pix); err != nil {
			r.d.ReleaseTexture(tex)
			return nil, 0, 0, err
		}
		return tex, w, h, nil
	}
	face := truetype.NewFace(f.Font(), &truetype.Options{Size: float64(f.Size()) * 1.25})
	defer face.Close()
	adv := font.MeasureString(face, text)
	met := face.Metrics()
	w := int(adv.Ceil()) + 2
	h := int((met.Ascent + met.Descent).Ceil()) + 2
	if w <= 2 || h <= 2 {
		return nil, 0, 0, errors.New("sdlgpu: empty text")
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fd := font.Drawer{Dst: img, Src: image.NewUniform(color.White), Face: face, Dot: fixed.P(1, 1+met.Ascent.Ceil())}
	fd.DrawString(text)
	tex, err := r.d.CreateTexture2D(uint32(w), uint32(h))
	if err != nil {
		return nil, 0, 0, err
	}
	if err := r.d.UploadRGBA(tex, img.Pix); err != nil {
		r.d.ReleaseTexture(tex)
		return nil, 0, 0, err
	}
	return tex, w, h, nil
}

func (r *Renderer) imageTexture(img *graphics.Image) (*Texture, error) {
	w, h := int(img.Width()), int(img.Height())
	rgba := make([]byte, w*h*4)
	pix := img.Pixels()
	for yy := 0; yy < h; yy++ {
		row := (h - 1 - yy) * w
		for xx := 0; xx < w; xx++ {
			c := pix[row+xx]
			i := (yy*w + xx) * 4
			rgba[i] = byte(c >> 16)
			rgba[i+1] = byte(c >> 8)
			rgba[i+2] = byte(c)
			rgba[i+3] = byte(c >> 24)
		}
	}
	tex, err := r.d.CreateTexture2D(uint32(w), uint32(h))
	if err != nil {
		return nil, err
	}
	if err := r.d.UploadRGBA(tex, rgba); err != nil {
		r.d.ReleaseTexture(tex)
		return nil, err
	}
	return tex, nil
}

// Present submits the recorded frame to the window swapchain.
func (r *Renderer) Present() error {
	cmd := sdlAcquireGPUCommandBuffer(r.d.handle)
	if cmd == nil {
		return fmt.Errorf("sdlgpu: command buffer: %s", errorString())
	}
	var swap unsafe.Pointer
	var sw, sh uint32
	if !sdlAcquireGPUSwapchain(cmd, r.window, &swap, &sw, &sh) || swap == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: swapchain: %s", errorString())
	}
	r.width, r.height = float32(sw), float32(sh)
	target := colorTarget{texture: swap, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{r.clear[0], r.clear[1], r.clear[2], r.clear[3]}}
	return r.presentInto(cmd, &target, sw, sh)
}

// presentInto submits the recorded commands into an already-begun
// command buffer against target (shared by Present and offscreen).
func (r *Renderer) presentInto(cmd unsafe.Pointer, target *colorTarget, sw, sh uint32) error {
	pass := sdlBeginGPURenderPass(cmd, target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return errors.New("sdlgpu: render pass")
	}
	// Explicit viewport: swapchain passes get one implicitly, but an
	// offscreen texture pass starts with a zero viewport and the
	// scissor below is then rejected ("Parameter 'scissor' is invalid").
	if sdlSetGPUViewport != nil {
		vp := gpuViewport{x: 0, y: 0, w: float32(sw), h: float32(sh), minDepth: 0, maxDepth: 1}
		sdlSetGPUViewport(pass, &vp)
	}
	var cur cmdKind = 255
	clip := r.ClipBounds()
	// SDL_GPU rejects a scissor equal to the full target on offscreen
	// passes (the swapchain path tolerates it). A full-surface clip is
	// the default state anyway, so only set a strict sub-rect.
	if !(clip.X <= 0 && clip.Y <= 0 && clip.Width >= float32(sw) && clip.Height >= float32(sh)) {
		setScissor(pass, clip)
	}
	for i := 0; i < len(r.cmds); {
		c := &r.cmds[i]
		if c.kind != cur {
			switch c.kind {
			case cmdRect:
				sdlBindGraphicsPipeline(pass, r.rectP.handle)
			case cmdSDF:
				sdlBindGraphicsPipeline(pass, r.sdfP.handle)
			case cmdTex:
				sdlBindGraphicsPipeline(pass, r.textP.handle)
			}
			cur = c.kind
		}
		// Batched SDF submission (RENDER-2): consecutive cmdSDF quads
		// share one vertex buffer + one draw through the full sdf8
		// program (the historical SDL Vulkan pipeline-compiler crash
		// does not reproduce on current SDL/llvmpipe; pixel-verified
		// by TestSDF8PipelineProbe).
		if c.kind == cmdSDF {
			j := i
			for j < len(r.cmds) && r.cmds[j].kind == cmdSDF {
				j++
			}
			vb, nverts, err := r.sdfBatchVertices(r.cmds[i:j], float32(sw), float32(sh))
			if err == nil && vb != nil {
				u := make([]float32, 100)
				u[0], u[1] = float32(sw), float32(sh)
				sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
				// sdf8 fragment uniforms (120 floats): screenSize,
				// clipEnabled=0 (scissor handles clipping; path clip
				// planes are not plumbed on this backend yet),
				// hasMatrix=0 (paint colour already filtered),
				// clipPlanes/colourMatrix zero-initialised.
				fu := make([]float32, 120)
				fu[0], fu[1] = float32(sw), float32(sh)
				if len(r.clipTable) > 0 {
					fu[2] = 1 // clipEnabled: rect test + plane loop in shader
					for i, pl := range r.clipTable {
						if i >= 24 {
							break
						}
						fu[4+i*4], fu[5+i*4], fu[6+i*4] = pl[0], pl[1], pl[2]
					}
				}
				sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&fu[0]), uint32(len(fu)*4))
				if r.whiteTex != nil {
					for unit := 0; unit < 8; unit++ {
						b := textureSamplerBinding{texture: r.whiteTex.handle, sampler: r.sampler.handle}
						sdlBindGPUFragmentSamplers(pass, uint32(unit), &b, 1)
					}
				}
				bb := bufferBinding{buffer: vb.handle}
				sdlBindGPUVertexBuffers(pass, 0, &bb, 1)
				sdlDrawGPUPrimitives(pass, uint32(nverts), 1, 0, 0)
				statPrimitives.Add(int64(nverts))
				statDrawCalls.Add(1)
				r.d.ReleaseBuffer(vb)
			}
			i = j
			continue
		}
		var vb *Buffer
		var err error
		switch c.kind {
		case cmdRect:
			if c.clipCount > 0 {
				if pl := r.rectClipPipeline(); pl != nil {
					sdlBindGraphicsPipeline(pass, pl.handle)
					vb, err = r.rectClipVertices(c)
					if err == nil {
						u := []float32{c.x + c.w/2, c.y + c.h/2, c.w, c.h, float32(sw), float32(sh), 0, 0}
						sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
						// rectclip.frag uniforms: color, color2,
						// blendMode, shapeType, gradientType, pad,
						// screenSize, clipEnabled, pad2, clipPlanes[24]
						// (96 floats) = 108 floats total.
						fu := make([]float32, 108)
						copy(fu[0:4], c.color[:])
						copy(fu[4:8], c.color[:])
						fu[12], fu[13] = float32(sw), float32(sh)
						fu[14] = 1 // clipEnabled
						for i, pln := range r.clipTable {
							if i >= 24 {
								break
							}
							fu[16+i*4], fu[17+i*4], fu[18+i*4] = pln[0], pln[1], pln[2]
						}
						sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&fu[0]), uint32(len(fu)*4))
					}
					break
				}
			}
			vb, err = r.rectVertices(c)
			if err == nil {
				u := []float32{c.x + c.w/2, c.y + c.h/2, c.w, c.h, float32(sw), float32(sh), 0, 0}
				sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
				fu := []float32{c.color[0], c.color[1], c.color[2], c.color[3], c.color[0], c.color[1], c.color[2], c.color[3], 0, 0, 0, 0}
				sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&fu[0]), uint32(len(fu)*4))
			}
		case cmdTex:
			if c.clipCount > 0 {
				if pl := r.textClipPipeline(); pl != nil {
					sdlBindGraphicsPipeline(pass, pl.handle)
					vb, err = r.texClipVertices(c)
					if err == nil {
						b := textureSamplerBinding{texture: c.tex.handle, sampler: r.sampler.handle}
						sdlBindGPUFragmentSamplers(pass, 0, &b, 1)
						u2 := []float32{float32(sw), float32(sh), 1, 0}
						sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u2[0]), uint32(len(u2)*4))
						// textclip.frag: text.frag's 24 floats +
						// clipPlanes[24] (96) = 120 floats.
						fu := make([]float32, 120)
						fu[0], fu[1] = float32(sw), float32(sh)
						fu[2] = 1 // clipEnabled (rect test + planes)
						if c.hasMatrix {
							fu[3] = 1
							m := c.matrix
							copy(fu[4:8], m[0:4])
							copy(fu[8:12], m[5:9])
							copy(fu[12:16], m[10:14])
							copy(fu[16:20], m[15:19])
							fu[20], fu[21], fu[22], fu[23] = m[4], m[9], m[14], m[19]
						}
						for i, pln := range r.clipTable {
							if i >= 24 {
								break
							}
							fu[24+i*4], fu[25+i*4], fu[26+i*4] = pln[0], pln[1], pln[2]
						}
						sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&fu[0]), uint32(len(fu)*4))
					}
					// Keep variant bound through the draw below.
					cur = 255
					break
				}
			}
			vb, err = r.texVertices(c)
			if err == nil {
				b := textureSamplerBinding{texture: c.tex.handle, sampler: r.sampler.handle}
				sdlBindGPUFragmentSamplers(pass, 0, &b, 1)
				u2 := []float32{float32(sw), float32(sh), 0, 0}
				sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u2[0]), uint32(len(u2)*4))
				// text.frag uniforms: screenSize, clipEnabled,
				// hasMatrix, colorMatrix[5]. clipEnabled when a rect
				// clip (or plane clip bounds) restricts this quad.
				fu := make([]float32, 24)
				fu[0], fu[1] = float32(sw), float32(sh)
				if c.clipMaxX < float32(sw) || c.clipMaxY < float32(sh) || c.clipMinX > 0 || c.clipMinY > 0 {
					fu[2] = 1 // clipEnabled (rect test in shader)
				}
				if c.hasMatrix {
					fu[3] = 1
					// Repack core [20]float32 (offset interleaved per
					// row) into the shader's vec4-row + offset-vec4
					// layout (same packing as render-gl's UBO).
					m := c.matrix
					copy(fu[4:8], m[0:4])
					copy(fu[8:12], m[5:9])
					copy(fu[12:16], m[10:14])
					copy(fu[16:20], m[15:19])
					fu[20], fu[21], fu[22], fu[23] = m[4], m[9], m[14], m[19]
				}
				sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&fu[0]), uint32(len(fu)*4))
			}
		}
		if err == nil && vb != nil {
			bb := bufferBinding{buffer: vb.handle}
			sdlBindGPUVertexBuffers(pass, 0, &bb, 1)
			sdlDrawGPUPrimitives(pass, 6, 1, 0, 0)
			statPrimitives.Add(6)
			statDrawCalls.Add(1)
			r.d.ReleaseBuffer(vb)
		}
		i++
	}
	sdlEndGPURenderPass(pass)
	tSubmit := time.Now()
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit: %s", errorString())
	}
	statSubmitNanos.Add(time.Since(tSubmit).Nanoseconds())
	statFlushes.Add(1)
	if os.Getenv("MEUI_GPU_STATS") != "" {
		st := GetFrameStats()
		fmt.Printf("[sdlgpu] prims=%d draws=%d flushes=%d submit=%.2fms\n",
			st.Primitives, st.DrawCalls, st.Flushes, float64(st.SubmitMicros)/1000)
	}
	// Keep resource lifetime simple for this first adapter.
	if sdlWaitForGPUIdle != nil {
		sdlWaitForGPUIdle(r.d.handle)
	}
	for i := range r.cmds {
		if r.cmds[i].tex != nil {
			r.d.ReleaseTexture(r.cmds[i].tex)
		}
	}
	r.cmds = r.cmds[:0]
	r.clipTable = r.clipTable[:0]
	r.clipBase, r.clipCount = 0, 0
	r.clipPlanesLive = false
	return nil
}

// rectClipVertices is rectclip's layout: pos2 + clipRange2 per vertex.
func (r *Renderer) rectClipVertices(c *frameCmd) (*Buffer, error) {
	b, n := float32(c.clipBase), float32(c.clipCount)
	q := []float32{
		-0.5, -0.5, b, n, 0.5, -0.5, b, n, 0.5, 0.5, b, n,
		-0.5, -0.5, b, n, 0.5, 0.5, b, n, -0.5, 0.5, b, n,
	}
	return r.d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&q[0])), len(q)*4))
}

// texClipVertices is textclip's layout: text's 12 floats + clipRange2.
func (r *Renderer) texClipVertices(c *frameCmd) (*Buffer, error) {
	b, n := float32(c.clipBase), float32(c.clipCount)
	q := []float32{
		c.x, c.y, 0, 0, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY, b, n,
		c.x + c.w, c.y, 1, 0, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY, b, n,
		c.x + c.w, c.y + c.h, 1, 1, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY, b, n,
		c.x, c.y, 0, 0, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY, b, n,
		c.x + c.w, c.y + c.h, 1, 1, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY, b, n,
		c.x, c.y + c.h, 0, 1, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY, b, n,
	}
	return r.d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&q[0])), len(q)*4))
}

func (r *Renderer) rectVertices(c *frameCmd) (*Buffer, error) {
	q := []float32{-0.5, -0.5, 0.5, -0.5, 0.5, 0.5, -0.5, -0.5, 0.5, 0.5, -0.5, 0.5}
	return r.d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&q[0])), len(q)*4))
}

func (r *Renderer) sdfVertices(c *frameCmd, sw, sh float32) (*Buffer, error) {
	v := sdfAppendQuad(nil, c, sw, sh)
	return r.d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&v[0])), len(v)*4))
}

// sdfAppendQuad appends one SDF quad's 6 vertices (32 floats each) to v.
// The vertex format is fully per-vertex (position, local coords,
// half-size, radius, color, size, flags), so consecutive quads can be
// batched into one buffer + one draw with identical output — this is
// the batched SDF submission (RENDER-2 step 1: batching; the texture-
// array glyphs/shape unification remains future work because the
// SDL Vulkan pipeline compiler crashed on the full SDF program).
func sdfAppendQuad(v []float32, c *frameCmd, sw, sh float32) []float32 {
	hw, hh := c.w/2, c.h/2
	put := func(lx, ly float32) {
		// sdf.vert treats in.pos as absolute pixels; centre the quad
		// on the rect centre (c.x/c.y are the min corner). The old
		// corner-centred quad drew every SDF shape shifted by
		// (-w/2,-h/2) — invisible in un-checked demos.
		v = append(v, c.x+c.w/2+lx*hw, c.y+c.h/2+ly*hh, lx, ly, hw, hh, c.radius, 0, 0,
			c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY,
			0, 0, 0, 0, 1, float32(c.clipBase), float32(c.clipCount), 0, 0, 0, 0, 0, 0, 0, 0)
	}
	put(-1, -1)
	put(1, -1)
	put(1, 1)
	put(-1, -1)
	put(1, 1)
	put(-1, 1)
	return v
}

// sdfBatchVertices builds one vertex buffer for a run of consecutive
// cmdSDF commands and returns the vertex count.
func (r *Renderer) sdfBatchVertices(cmds []frameCmd, sw, sh float32) (*Buffer, int, error) {
	if len(cmds) == 0 {
		return nil, 0, nil
	}
	v := make([]float32, 0, len(cmds)*6*32)
	for i := range cmds {
		v = sdfAppendQuad(v, &cmds[i], sw, sh)
	}
	vb, err := r.d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&v[0])), len(v)*4))
	if err != nil {
		return nil, 0, err
	}
	return vb, len(cmds) * 6, nil
}

func (r *Renderer) texVertices(c *frameCmd) (*Buffer, error) {
	q := []float32{
		c.x, c.y, 0, 0, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY,
		c.x + c.w, c.y, 1, 0, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY,
		c.x + c.w, c.y + c.h, 1, 1, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY,
		c.x, c.y, 0, 0, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY,
		c.x + c.w, c.y + c.h, 1, 1, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY,
		c.x, c.y + c.h, 0, 1, c.color[0], c.color[1], c.color[2], c.color[3], c.clipMinX, c.clipMinY, c.clipMaxX, c.clipMaxY,
	}
	return r.d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&q[0])), len(q)*4))
}

func setScissor(pass unsafe.Pointer, clip graphics.Rect) {
	if sdlSetGPUScissor == nil {
		return
	}
	x := int32(clip.X)
	y := int32(clip.Y)
	w := int32(clip.Width)
	h := int32(clip.Height)
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	sdlSetGPUScissor(pass, x, y, w, h)
}

func colorToRGBA(c graphics.Color, alpha float32) [4]float32 {
	// graphics.Color is 0xAARRGGBB: alpha occupies the high byte and
	// blue the low byte. (The previous order treated it as ARGB,
	// turning opaque red into transparent yellow in every pipeline
	// that consumes paintRGBA.)
	return [4]float32{float32(uint8(c>>16)) / 255, float32(uint8(c>>8)) / 255, float32(uint8(c)) / 255, float32(uint8(c>>24)) / 255 * alpha}
}
func paintRGBA(p *graphics.Paint) [4]float32 {
	if p == nil {
		return [4]float32{1, 1, 1, 1}
	}
	a := float32(1)
	if p.GlobalAlpha() >= 0 {
		a = p.GlobalAlpha()
	}
	// Colour-matrix filters (RENDER-3): FilteredColor applies the
	// matrix to the base colour CPU-side, exact for solid paints
	// (the GL backend does the same at its mgPaint seam). Image/text
	// channel mixing needs the shader matrix; shapes are exact here.
	return colorToRGBA(p.FilteredColor(), a)
}
func intersect(a, b graphics.Rect) graphics.Rect {
	x := maxf(a.X, b.X)
	y := maxf(a.Y, b.Y)
	x2 := minf(a.X+a.Width, b.X+b.Width)
	y2 := minf(a.Y+a.Height, b.Y+b.Height)
	return graphics.Rect{X: x, Y: y, Width: maxf(0, x2-x), Height: maxf(0, y2-y)}
}
func minf(a, b float32) float32 {
	if a < b {
		return a
	}
	return b
}
func maxf(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
func absf(a float32) float32 {
	if a < 0 {
		return -a
	}
	return a
}

var _ graphics.Device = (*Renderer)(nil)
