// Command canvas-demo drives a MeUI Canvas through the SDL GPU renderer.
package main

import (
	"flag"
	"log"
	"time"

	"github.com/sixnineone/meui-render-sdlgpu"
	"github.com/sixnineone/meui/graphics"
)

func main() {
	frames := flag.Int("frames", 120, "frames to present (0 = forever)")
	flag.Parse()
	d, err := sdlgpu.New(false)
	if err != nil {
		log.Fatal(err)
	}
	win := d.CreateWindow("meui canvas sdlgpu", 800, 600)
	if win == nil {
		log.Fatal("create window failed")
	}
	if err := d.Claim(win); err != nil {
		log.Fatal(err)
	}
	r, err := sdlgpu.NewRendererForDevice(d, win, 800, 600)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { r.Close(); d.DestroyWindow(win) }()

	c := graphics.NewCanvas(r)
	for i := 0; *frames == 0 || i < *frames; i++ {
		r.Clear(0xFF10141C)
		bg := graphics.NewPaint()
		bg.SetColor(graphics.RGB(28, 36, 52))
		c.DrawRoundedRect(graphics.NewRect(40, 40, 720, 520), 24, 24, bg)
		accent := graphics.NewPaint()
		accent.SetColor(graphics.RGB(64, 160, 240))
		c.DrawRoundedRect(graphics.NewRect(80+float32(i%120), 100, 260, 120), 18, 18, accent)
		accent.SetColor(graphics.RGB(230, 100, 70))
		c.DrawCircle(560, 200, 70, accent)
		text := graphics.NewPaint()
		text.SetColor(graphics.RGB(240, 244, 250))
		c.DrawText("MeUI on SDL3 GPU", 80, 300, graphics.SystemFont, text)
		c.DrawText("Canvas → SDL_GPU → Vulkan", 80, 350, graphics.SystemFont, text)
		if err := r.Present(); err != nil {
			log.Fatal(err)
		}
		time.Sleep(16 * time.Millisecond)
	}
}
