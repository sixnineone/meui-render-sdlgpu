// Command sdlgpu-demo presents a moving rectangle through the SDL3 GPU backend.
// It is a minimal smoke test for the native device, swapchain and rect
// pipeline; it is not a MeUI widget host yet.
package main

import (
	"flag"
	"log"
	"time"

	"github.com/sixnineone/meui-render-sdlgpu"
	"github.com/sixnineone/meui-shaders"
)

func main() {
	frames := flag.Int("frames", 120, "frames to present (0 = forever)")
	flag.Parse()

	d, err := sdlgpu.New(false)
	if err != nil {
		log.Fatal(err)
	}
	defer d.Close()
	win := d.CreateWindow("meui sdlgpu demo", 800, 600)
	if win == nil {
		log.Fatal("create window failed")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		log.Fatal(err)
	}
	defer d.ReleaseWindow(win)

	vsCode, err := shaders.Read("spirv", "rect.vert.spv")
	if err != nil {
		log.Fatal(err)
	}
	fsCode, err := shaders.Read("spirv", "rect.frag.spv")
	if err != nil {
		log.Fatal(err)
	}
	vs, err := d.CreateShader(0, 1<<1, "vs_main", vsCode, 1)
	if err != nil {
		log.Fatal(err)
	}
	defer d.ReleaseShader(vs)
	fs, err := d.CreateShader(1, 1<<1, "fs_main", fsCode, 1)
	if err != nil {
		log.Fatal(err)
	}
	defer d.ReleaseShader(fs)
	p, err := d.CreateRectPipeline(vs, fs, win)
	if err != nil {
		log.Fatal(err)
	}
	defer d.ReleasePipeline(p)

	for i := 0; *frames == 0 || i < *frames; i++ {
		x := float32(400) + float32(i%80)*2
		if err := d.DrawRect(win, p, x, 300, 200, 120, [4]float32{0.2, 0.6, 0.9, 1}); err != nil {
			log.Fatal(err)
		}
		time.Sleep(16 * time.Millisecond)
	}
}
