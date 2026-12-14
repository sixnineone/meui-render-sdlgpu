package sdlgpu

import (
	"fmt"
	"testing"
	"unsafe"

	"github.com/sixnineone/meui-shaders"
	"github.com/sixnineone/meui/graphics"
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
