# meui-render-sdlgpu

SDL3 GPU backend for MeUI. Uses SDL's native GPU abstraction, so the same
device code targets Vulkan, Metal and Direct3D 12.

Current state:

- creates a real SDL GPU device;
- selects the native driver (Vulkan on Linux, Metal on macOS, D3D12 on Windows);
- creates/claims windows;
- acquires swapchains, clears them and submits real frames.

Verified on Linux with SDL 3.4.20 + Vulkan (lavapipe): device creation and
window clear/present pass.

Not yet implemented:

- shader compilation/loading into SDL_GPUShader;
- vertex/index buffers;
- the MeUI SDF/text/image pipelines;
- `graphics.Device` integration.

The WGSL-generated artifacts in `meui-shaders` are the intended shader source.
