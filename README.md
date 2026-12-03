# meui-render-sdlgpu

SDL3 GPU backend for MeUI. Uses SDL's native GPU abstraction, so the same
device code targets Vulkan, Metal and Direct3D 12.

## Canvas renderer

`NewRenderer` / `NewRendererForDevice` implement `graphics.Device`. Draw calls
are recorded into a frame and submitted by `Present`; `cmd/canvas-demo` drives a
real MeUI Canvas (rounded panels, circles and text) through Vulkan.

## Current state:

- creates a real SDL GPU device;
- selects the native driver (Vulkan on Linux, Metal on macOS, D3D12 on Windows);
- creates/claims windows;
- acquires swapchains, clears them and submits real frames;
- creates `SDL_GPUShader` objects from the generated SPIR-V;
- builds pipelines for `tri`, `rect`, simplified `sdf` and `text`;
- uploads vertex buffers, binds sampler/texture pairs and pushes uniforms;
- uploads RGBA textures through transfer buffers;
- rasterises real strings with the core graphics font and draws them through
  the text pipeline;
- draws triangles, rectangles, rounded SDF rectangles and textured quads.

Verified on Linux with SDL 3.4.20 + Vulkan (lavapipe): device creation and
window clear/present pass.

Not yet implemented:

- the MeUI SDF/text/image pipelines and their texture arrays;
- `graphics.Device` integration.

The WGSL-generated artifacts in `meui-shaders` are the intended shader source.
