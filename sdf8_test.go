package sdlgpu

import (
	"fmt"
	"testing"
	"unsafe"

	"github.com/sixnineone/meui-shaders"
	"github.com/sixnineone/meui/graphics"
	"github.com/sixnineone/meui/graphics/enums/pathop"
)

// drawSDFRectToTexture mirrors Device.DrawSDFRect but renders into
// tex instead of the swapchain (test helper; same vertex layout and
// push-uniform shape as the batched SDF submission).
func (d *Device) drawSDFRectToTexture(p *Pipeline, tex *Texture, radius, x, y, w, h float32, color [4]float32) error {
	hw, hh := w/2, h/2
	verts := make([]float32, 0, 6*32)
	put := func(lx, ly float32) {
		verts = append(verts,
			x+w/2+lx*hw, y+h/2+ly*hh, lx, ly, hw, hh,
			radius, 0, 0,
			color[0], color[1], color[2], color[3],
			0, 0, float32(w), float32(h),
			0, 0, 0, 0, 1,
			0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		)
	}
	put(-1, -1)
	put(1, -1)
	put(1, 1)
	put(-1, -1)
	put(1, 1)
	put(-1, 1)
	vb, err := d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&verts[0])), len(verts)*4))
	if err != nil {
		return err
	}
	defer d.ReleaseBuffer(vb)

	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return fmt.Errorf("probe cmd: %s", errorString())
	}
	target := colorTarget{texture: tex.handle, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{0, 0, 0, 0}}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("probe pass: %s", errorString())
	}
	if sdlSetGPUViewport != nil {
		vp := gpuViewport{x: 0, y: 0, w: float32(tex.width), h: float32(tex.height), minDepth: 0, maxDepth: 1}
		sdlSetGPUViewport(pass, &vp)
	}
	sdlBindGraphicsPipeline(pass, p.handle)
	// Bind dummy textures to all 8 sampler slots: Vulkan requires
	// valid descriptors for every declared binding at draw time,
	// even ones the mode-0 path never samples.
	samp, serr := d.CreateNearestSampler()
	if serr != nil {
		return serr
	}
	defer d.ReleaseSampler(samp)
	whiteTex, terr := d.CreateTexture2D(1, 1)
	if terr != nil {
		return terr
	}
	defer d.ReleaseTexture(whiteTex)
	if err := d.UploadRGBA(whiteTex, []byte{255, 255, 255, 255}); err != nil {
		return err
	}
	for unit := 0; unit < 8; unit++ {
		b := textureSamplerBinding{texture: whiteTex.handle, sampler: samp.handle}
		sdlBindGPUFragmentSamplers(pass, uint32(unit), &b, 1)
	}
	vbnd := bufferBinding{buffer: vb.handle}
	sdlBindGPUVertexBuffers(pass, 0, &vbnd, 1)
	u := make([]float32, 100)
	u[0], u[1] = float32(tex.width), float32(tex.height)
	sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
	// sdf8 fragment uniforms: screenSize2 + clipEnabled + hasMatrix +
	// clipPlanes[24] + colorMatrix[5] = 120 floats. Push them too —
	// SDL may reject draws whose push size mismatches the shader.
	fu := make([]float32, 120)
	fu[0], fu[1] = float32(tex.width), float32(tex.height)
	sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&fu[0]), uint32(len(fu)*4))
	sdlDrawGPUPrimitives(pass, 6, 1, 0, 0)
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("probe submit: %s", errorString())
	}
	if sdlWaitForGPUIdle != nil {
		sdlWaitForGPUIdle(d.handle)
	}
	return nil
}

// Probe (RENDER-2 retest): does SDL's Vulkan pipeline compiler still
// crash on the full sdf8 program (8 texture bindings + 24-plane clip
// array uniform)? The simplified sdf_simple shader exists because
// this crashed historically. Survival + correct pixels unblocks
// texture-array unification; a crash reproduces the constraint.
func TestSDF8PipelineProbe(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	defer d.Close()
	win := d.CreateWindow("sdf8-probe", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)

	vcode, err := shaders.Read("spirv", "sdf.vert.spv")
	if err != nil {
		t.Fatal(err)
	}
	fcode, err := shaders.Read("spirv", "sdf8.frag.spv")
	if err != nil {
		t.Fatal(err)
	}
	vs, err := d.CreateShader(shaderStageVertex, shaderFormatSPIRVValue, "vs_main", vcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShaderWithSamplers(shaderStageFragment, shaderFormatSPIRVValue, "fs_main", fcode, 8, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreateSDFPipeline(vs, fs, win)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleasePipeline(p)
	t.Log("sdf8 pipeline created without crash")

	// Draw one rounded rect into an offscreen target matching the
	// pipeline (swapchain) format and read it back.
	format := sdlGetSwapchainFormat(d.handle, win)
	tex, err := d.CreateRenderTargetTextureFormat(64, 64, uint32(format))
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseTexture(tex)
	if err := d.drawSDFRectToTexture(p, tex, 24, 8, 8, 48, 48, [4]float32{0.9, 0.2, 0.2, 1}); err != nil {
		t.Fatal(err)
	}
	rgba, err := d.DownloadRGBA(tex)
	if err != nil {
		t.Fatal(err)
	}
	px := rgba[(32*64+32)*4 : (32*64+32)*4+4]
	t.Logf("sdf8 center pixel BGRA=%v", px)
	nz, firstX, firstY := 0, -1, -1
	for i := 0; i+3 < len(rgba); i += 4 {
		if rgba[i] != 0 || rgba[i+1] != 0 || rgba[i+2] != 0 || rgba[i+3] != 0 {
			nz++
			if firstX < 0 {
				firstX, firstY = (i/4)%64, (i/4)/64
			}
		}
	}
	t.Logf("nonzero=%d first=(%d,%d) err=%s", nz, firstX, firstY, errorString())
	// BGRA8 swapchain: bytes B,G,R,A. Red-ish => R high.
	if px[2] < 150 {
		t.Fatalf("sdf8 center=%v, want red dominant", px)
	}
}

// Control 2: the production batched-SDF path (Renderer.RenderOffscreen
// with a rounded rect) — does SDF land pixels at all on this backend?
func TestSDFBatchedOffscreenControl(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("sdf-control", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 64, 64)
	if err != nil {
		t.Skipf("renderer: %v", err)
	}
	defer r.Close()
	red := graphics.NewPaint()
	red.SetColor(0xFFFF0000)
	img, err := r.RenderOffscreen(64, 64, func(c *graphics.Canvas) {
		c.DrawRoundedRect(graphics.Rect{X: 8, Y: 8, Width: 48, Height: 48}, 12, 12, red)
	})
	if err != nil {
		t.Fatal(err)
	}
	px := img.Pixels()
	center := px[32*64+32]
	t.Logf("batched sdf center=%08x", center)
	if center>>16&0xFF < 150 {
		t.Fatalf("batched SDF produced no red at center: %08x", center)
	}
}

// Clip planes (RENDER-4 plumbing): a diamond clip path must restrict
// the SDF quad to the diamond interior on the sdf8 path.
func TestSDFClipPathPlanes(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("sdf-clip", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 64, 64)
	if err != nil {
		t.Skipf("renderer: %v", err)
	}
	defer r.Close()

	red := graphics.NewPaint()
	red.SetColor(0xFFFF0000)
	diamond := graphics.NewPath()
	diamond.MoveTo(graphics.Point{X: 32, Y: 2})
	diamond.LineTo(graphics.Point{X: 62, Y: 32})
	diamond.LineTo(graphics.Point{X: 32, Y: 62})
	diamond.LineTo(graphics.Point{X: 2, Y: 32})
	diamond.Close()

	img, err := r.RenderOffscreen(64, 64, func(c *graphics.Canvas) {
		if ok := c.ClipPath(diamond); !ok {
			t.Error("ClipPath returned false for convex diamond")
		}
		c.DrawRoundedRect(graphics.Rect{X: 0, Y: 0, Width: 64, Height: 64}, 0, 0, red)
	})
	if err != nil {
		t.Fatal(err)
	}
	px := img.Pixels()
	at := func(x, y int) uint32 { return px[y*64+x] }
	if at(32, 32)>>16&0xFF < 200 {
		t.Fatalf("diamond center=%08x, want opaque red", at(32, 32))
	}
	if at(4, 4) != 0 {
		t.Fatalf("corner=%08x, want clipped to transparent", at(4, 4))
	}
	// (32,4) is inside (just below the top vertex); (6,6) is outside
	// the upper-left edge (edge x range at y=6 is ~28..36).
	if at(6, 6) != 0 {
		t.Fatalf("edge-outside=%08x, want clipped", at(6, 6))
	}
	if at(32, 4)>>16&0xFF < 200 {
		t.Fatalf("near-top=%08x, want red (inside diamond)", at(32, 4))
	}
}

// Colour-matrix filters (RENDER-3 plumbing): a grayscale-filtered
// paint must render gray through paintRGBA's FilteredColor path.
func TestSDFColorMatrixFilter(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("sdf-filter", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 64, 64)
	if err != nil {
		t.Skipf("renderer: %v", err)
	}
	defer r.Close()

	red := graphics.NewPaint()
	red.SetColor(0xFFFF0000)
	red.SetColorMatrix(graphics.GrayscaleColorMatrix())
	img, err := r.RenderOffscreen(64, 64, func(c *graphics.Canvas) {
		c.DrawRoundedRect(graphics.Rect{X: 8, Y: 8, Width: 48, Height: 48}, 0, 0, red)
	})
	if err != nil {
		t.Fatal(err)
	}
	px := img.Pixels()
	c := px[32*64+32]
	r8, g8, b8 := uint8(c>>16), uint8(c>>8), uint8(c)
	if r8 != g8 || g8 != b8 || r8 < 40 || r8 > 80 {
		t.Fatalf("filtered center=%08x, want gray ~(54,54,54)", c)
	}
}

// Colour matrix on textured draws (text.frag hasMatrix path): a red
// image under a grayscale matrix paint must render gray.
func TestTexColorMatrixFilter(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("tex-filter", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 64, 64)
	if err != nil {
		t.Skipf("renderer: %v", err)
	}
	defer r.Close()

	// 2x2 all-red image.
	img := graphics.NewImage([]uint32{0xFFFF0000, 0xFFFF0000, 0xFFFF0000, 0xFFFF0000}, 2, 2)
	paint := graphics.NewPaint()
	paint.SetColorMatrix(graphics.GrayscaleColorMatrix())
	out, err := r.RenderOffscreen(64, 64, func(c *graphics.Canvas) {
		c.DrawImageInRect(img, graphics.Rect{X: 8, Y: 8, Width: 48, Height: 48}, nil, paint)
	})
	if err != nil {
		t.Fatal(err)
	}
	px := out.Pixels()
	c := px[32*64+32]
	r8, g8, b8 := uint8(c>>16), uint8(c>>8), uint8(c)
	if r8 != g8 || g8 != b8 || r8 < 40 || r8 > 80 {
		t.Fatalf("filtered image center=%08x, want gray ~(54,54,54)", c)
	}
}

// Rect clip on textured draws: clip to left half; right half of the
// image must be discarded by the shader rect test.
func TestTexRectClip(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("tex-clip", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 64, 64)
	if err != nil {
		t.Skipf("renderer: %v", err)
	}
	defer r.Close()

	img := graphics.NewImage([]uint32{0xFFFF0000, 0xFFFF0000, 0xFFFF0000, 0xFFFF0000}, 2, 2)
	paint := graphics.NewPaint()
	out, err := r.RenderOffscreen(64, 64, func(c *graphics.Canvas) {
		c.ClipRect(graphics.Rect{X: 0, Y: 0, Width: 32, Height: 64}, pathop.Intersect, false)
		c.DrawImageInRect(img, graphics.Rect{X: 0, Y: 8, Width: 64, Height: 48}, nil, paint)
	})
	if err != nil {
		t.Fatal(err)
	}
	px := out.Pixels()
	at := func(x, y int) uint32 { return px[y*64+x] }
	if at(16, 32)>>16&0xFF < 200 {
		t.Fatalf("left=%08x, want red inside clip", at(16, 32))
	}
	if at(48, 32) != 0 {
		t.Fatalf("right=%08x, want clipped to transparent", at(48, 32))
	}
}

// Clip planes on the rect pipeline (rectclip variant): a plain
// DrawRect under a diamond ClipPath must be plane-clipped.
func TestRectClipPathPlanes(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("rect-clip", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 64, 64)
	if err != nil {
		t.Skipf("renderer: %v", err)
	}
	defer r.Close()

	red := graphics.NewPaint()
	red.SetColor(0xFFFF0000)
	diamond := graphics.NewPath()
	diamond.MoveTo(graphics.Point{X: 32, Y: 2})
	diamond.LineTo(graphics.Point{X: 62, Y: 32})
	diamond.LineTo(graphics.Point{X: 32, Y: 62})
	diamond.LineTo(graphics.Point{X: 2, Y: 32})
	diamond.Close()

	img, err := r.RenderOffscreen(64, 64, func(c *graphics.Canvas) {
		if ok := c.ClipPath(diamond); !ok {
			t.Error("ClipPath returned false for convex diamond")
		}
		c.DrawRect(graphics.Rect{X: 0, Y: 0, Width: 64, Height: 64}, red)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("clipVariantFailed=%v rectClipP=%v clipCountNow=%d", r.clipVariantFailed, r.rectClipP != nil, r.clipCount)
	px := img.Pixels()
	at := func(x, y int) uint32 { return px[y*64+x] }
	if at(32, 32)>>16&0xFF < 200 {
		t.Fatalf("rect center=%08x, want red", at(32, 32))
	}
	if at(4, 4) != 0 {
		t.Fatalf("rect corner=%08x, want plane-clipped transparent", at(4, 4))
	}
	if at(6, 6) != 0 {
		t.Fatalf("rect edge-outside=%08x, want plane-clipped", at(6, 6))
	}
}

// Clip planes on the text pipeline (textclip variant): a diamond
// ClipPath must restrict an image draw.
func TestTexClipPathPlanes(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("tex-clipplanes", 64, 64)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 64, 64)
	if err != nil {
		t.Skipf("renderer: %v", err)
	}
	defer r.Close()

	img2 := graphics.NewImage([]uint32{0xFFFF0000, 0xFFFF0000, 0xFFFF0000, 0xFFFF0000}, 2, 2)
	diamond := graphics.NewPath()
	diamond.MoveTo(graphics.Point{X: 32, Y: 2})
	diamond.LineTo(graphics.Point{X: 62, Y: 32})
	diamond.LineTo(graphics.Point{X: 32, Y: 62})
	diamond.LineTo(graphics.Point{X: 2, Y: 32})
	diamond.Close()

	out, err := r.RenderOffscreen(64, 64, func(c *graphics.Canvas) {
		if ok := c.ClipPath(diamond); !ok {
			t.Error("ClipPath returned false for convex diamond")
		}
		c.DrawImageInRect(img2, graphics.Rect{X: 0, Y: 0, Width: 64, Height: 64}, nil, graphics.NewPaint())
	})
	if err != nil {
		t.Fatal(err)
	}
	px := out.Pixels()
	at := func(x, y int) uint32 { return px[y*64+x] }
	if at(32, 32)>>16&0xFF < 200 {
		t.Fatalf("tex center=%08x, want red", at(32, 32))
	}
	if at(4, 4) != 0 {
		t.Fatalf("tex corner=%08x, want plane-clipped transparent", at(4, 4))
	}
}
