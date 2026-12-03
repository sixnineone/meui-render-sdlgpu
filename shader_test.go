package sdlgpu

import (
	"testing"
	"unsafe"

	"github.com/sixnineone/meui-shaders"
	"github.com/sixnineone/meui/graphics"
)

func TestCreateShader(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	if d.Driver() != "vulkan" {
		t.Skipf("SPIR-V test needs Vulkan, driver=%s", d.Driver())
	}
	for _, tc := range []struct {
		name  string
		stage int
	}{
		{"tri.vert.spv", shaderStageVertex},
		{"tri.frag.spv", shaderStageFragment},
	} {
		code, err := shaders.Read("spirv", tc.name)
		if err != nil {
			t.Fatal(err)
		}
		s, err := d.CreateShader(tc.stage, shaderFormatSPIRVValue, "vs_main", code, 1)
		if tc.stage == shaderStageFragment { // fragment entry is fs_main
			s, err = d.CreateShader(tc.stage, shaderFormatSPIRVValue, "fs_main", code, 1)
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		d.ReleaseShader(s)
	}
}

func TestCreatePipeline(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan, driver=%s", d.Driver())
	}
	win := d.CreateWindow("pipeline-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)
	vcode, _ := shaders.Read("spirv", "tri.vert.spv")
	fcode, _ := shaders.Read("spirv", "tri.frag.spv")
	vs, err := d.CreateShader(shaderStageVertex, shaderFormatSPIRVValue, "vs_main", vcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShader(shaderStageFragment, shaderFormatSPIRVValue, "fs_main", fcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreatePipeline(vs, fs, win)
	if err != nil {
		t.Fatal(err)
	}
	d.ReleasePipeline(p)
}

func TestDrawTriangle(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	win := d.CreateWindow("triangle-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)
	vcode, _ := shaders.Read("spirv", "tri.vert.spv")
	fcode, _ := shaders.Read("spirv", "tri.frag.spv")
	vs, err := d.CreateShader(shaderStageVertex, shaderFormatSPIRVValue, "vs_main", vcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShader(shaderStageFragment, shaderFormatSPIRVValue, "fs_main", fcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreatePipeline(vs, fs, win)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleasePipeline(p)

	verts := []float32{
		160, 40, 1, 0, 0, 1, 0, 0, 1, 0, 0, 320, 240,
		40, 200, 0, 1, 0, 0, 1, 0, 1, 0, 0, 320, 240,
		280, 200, 0, 0, 1, 0, 0, 1, 1, 0, 0, 320, 240,
	}
	vb, err := d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&verts[0])), len(verts)*4))
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseBuffer(vb)
	ubo := []float32{320, 240, 0, 0}
	if err := d.DrawTriangle(win, p, vb, ubo); err != nil {
		t.Fatal(err)
	}
}

func TestDrawRect(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	defer d.Close()
	win := d.CreateWindow("rect-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)
	vcode, _ := shaders.Read("spirv", "rect.vert.spv")
	fcode, _ := shaders.Read("spirv", "rect.frag.spv")
	vs, err := d.CreateShader(shaderStageVertex, shaderFormatSPIRVValue, "vs_main", vcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShader(shaderStageFragment, shaderFormatSPIRVValue, "fs_main", fcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreateRectPipeline(vs, fs, win)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleasePipeline(p)
	if err := d.DrawRect(win, p, 160, 120, 200, 120, [4]float32{0.2, 0.6, 0.9, 1}); err != nil {
		t.Fatal(err)
	}
}

func TestDrawSDFRect(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	defer d.Close()
	win := d.CreateWindow("sdf-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)
	vcode, _ := shaders.Read("spirv", "sdf.vert.spv")
	fcode, _ := shaders.Read("spirv", "sdf_simple.frag.spv")
	vs, err := d.CreateShader(shaderStageVertex, shaderFormatSPIRVValue, "vs_main", vcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShader(shaderStageFragment, shaderFormatSPIRVValue, "fs_main", fcode, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreateSDFPipeline(vs, fs, win)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleasePipeline(p)
	if err := d.DrawSDFRect(win, p, 24, 160, 120, 200, 120, [4]float32{0.9, 0.4, 0.2, 1}); err != nil {
		t.Fatal(err)
	}
}

func TestDrawTextQuad(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	defer d.Close()
	win := d.CreateWindow("text-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)
	tex, err := d.CreateTexture2D(2, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseTexture(tex)
	samp, err := d.CreateNearestSampler()
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseSampler(samp)
	vcode, _ := shaders.Read("spirv", "text.vert.spv")
	fcode, _ := shaders.Read("spirv", "text.frag.spv")
	vs, err := d.CreateShader(shaderStageVertex, shaderFormatSPIRVValue, "vs_main", vcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShaderWithSamplers(shaderStageFragment, shaderFormatSPIRVValue, "fs_main", fcode, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreateTextPipeline(vs, fs, win)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleasePipeline(p)
	if err := d.DrawTextQuad(win, p, tex, samp, 120, 100, 80, 24, [4]float32{1, 1, 1, 1}); err != nil {
		t.Fatal(err)
	}
}

func TestUploadTexture(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	tx, err := d.CreateTexture2D(2, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseTexture(tx)
	pix := []byte{255, 0, 0, 255, 0, 255, 0, 255, 0, 0, 255, 255, 255, 255, 255, 255}
	if err := d.UploadRGBA(tx, pix); err != nil {
		t.Fatal(err)
	}
}

func TestDrawString(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	defer d.Close()
	win := d.CreateWindow("text-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)
	vcode, _ := shaders.Read("spirv", "text.vert.spv")
	fcode, _ := shaders.Read("spirv", "text.frag.spv")
	vs, err := d.CreateShader(shaderStageVertex, shaderFormatSPIRVValue, "vs_main", vcode, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShaderWithSamplers(shaderStageFragment, shaderFormatSPIRVValue, "fs_main", fcode, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreateTextPipeline(vs, fs, win)
	if err != nil {
		t.Fatal(err)
	}
	defer d.ReleasePipeline(p)
	if err := d.DrawString(win, p, 40, 100, "Hello MeUI", graphics.SystemFont, graphics.RGB(255, 255, 255)); err != nil {
		t.Fatal(err)
	}
}
