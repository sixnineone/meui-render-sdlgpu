package sdlgpu

import (
	"testing"

	"github.com/sixnineone/meui/graphics"
	"github.com/sixnineone/meui/graphics/enums/pathop"
)

func TestRendererCanvasPresent(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	win := d.CreateWindow("renderer-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { r.Close(); d.DestroyWindow(win) }()

	c := graphics.NewCanvas(r)
	r.Clear(0xFF102030)
	p := graphics.NewPaint()
	p.SetColor(graphics.RGB(220, 60, 40))
	c.DrawRect(graphics.NewRect(20, 20, 120, 60), p)
	c.DrawRoundedRect(graphics.NewRect(160, 20, 120, 60), 16, 16, p)
	p.SetColor(graphics.RGB(255, 255, 255))
	c.DrawText("MeUI GPU", 24, 110, graphics.SystemFont, p)
	if err := r.Present(); err != nil {
		t.Fatal(err)
	}
}

func TestRendererImageAndClip(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	if d.Driver() != "vulkan" {
		t.Skipf("needs Vulkan")
	}
	win := d.CreateWindow("renderer-image", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	r, err := NewRendererForDevice(d, win, 320, 240)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { r.Close(); d.DestroyWindow(win) }()
	c := graphics.NewCanvas(r)
	r.Clear(0xFF000000)
	img := graphics.NewImage([]uint32{0xFFFF0000, 0xFF00FF00, 0xFF0000FF, 0xFFFFFFFF}, 2, 2)
	c.DrawImageInRect(img, graphics.NewRect(40, 40, 80, 80), nil, graphics.NewPaint())
	c.Save()
	c.ClipRect(graphics.NewRect(100, 100, 100, 80), pathop.Intersect, true)
	p := graphics.NewPaint()
	p.SetColor(graphics.RGB(200, 200, 40))
	c.DrawRect(graphics.NewRect(80, 80, 180, 160), p)
	c.Restore()
	if err := r.Present(); err != nil {
		t.Fatal(err)
	}
}
