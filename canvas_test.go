package sdlgpu

import (
	"testing"

	"github.com/sixnineone/meui/graphics"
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
