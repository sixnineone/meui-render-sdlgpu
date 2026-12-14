# meui-render-sdlgpu

SDL3 GPU backend for MeUI. One device implementation targets Vulkan, Metal and
Direct3D 12 through SDL's native GPU abstraction.

## Canvas renderer

`NewRenderer` / `NewRendererForDevice` implement `graphics.Device`. Draw calls
are recorded into a frame and submitted by `Present`; `cmd/canvas-demo` drives a
real MeUI Canvas through the backend.

Implemented:

- real SDL GPU device creation and native driver selection (`vulkan`, `metal`,
  `direct3d12`);
- window creation/claim, swapchain acquisition, clear and present;
- SPIR-V/MSL/DXIL shader creation from generated `meui-shaders` artifacts;
- pipelines for triangles, rects, simplified SDF and glyph text;
- vertex/uniform uploads, sampler/texture binding and push uniforms;
- RGBA texture uploads through transfer buffers;
- real strings through the core font/atlas path;
- triangles, rectangles, rounded SDF rectangles and textured image quads.

## Runtime verification

`TestOffscreenClear` creates a native GPU device, a 64×64 color target, runs a
render pass, submits it and waits. It passes on GitHub Actions for:

| Platform | Driver |
|---|---|
| Ubuntu 24.04 + Mesa | Vulkan |
| macOS arm64 | Metal |
| Windows Server 2025 | Direct3D 12 |

Workflow: `.github/workflows/runtime.yml` in this repository. This proves native
command submission, not an interactive window/swapchain on every host.

## Limitations

- The full `sdf8` SDF program (8 texture bindings, clip-plane and
  colour-matrix uniforms) is the default since v0.2.10: the historical
  SDL Vulkan pipeline-compiler crash does not reproduce on current
  SDL/llvmpipe (pixel-verified by `TestSDF8PipelineProbe`). Clip planes
  and the colour matrix are not yet plumbed through the canvas adapter
  (scissor clipping and filtered paint colours cover current widgets);
  empty sampler slots bind a shared 1x1 white texture.
- Rotation-aware presentation paths and offscreen path/arc tessellation are not
  implemented.
- `RenderOffscreen` pixel-verified on llvmpipe Vulkan (2026-12-14):
  `TestRenderOffscreenReturnsPixels` asserts the drawn pixels, and a
  clear-colour readback guards the load-op. (Third-party drivers may
  still differ; the test skips only when no window/device exists.)
- Metal/D3D12 are tested offscreen; full window presentation still needs a
  platform host smoke test.

```sh
go run ./cmd/canvas-demo -frames 3
go run ./cmd/sdlgpu-demo
```

MIT.
