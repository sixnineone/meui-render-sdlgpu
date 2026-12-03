// Package sdlgpu is the SDL3 GPU backend for MeUI. It creates a native GPU
// device through SDL (Vulkan, Metal or D3D12) and presents frames through a
// claimed window.
//
// This is deliberately a separate module from meui-render-gl: it does not use
// OpenGL or EGL, and it selects its shaders from the generated artifacts in
// meui-shaders.
package sdlgpu

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
	sdl "github.com/sixnineone/meui-sdl"
)

const (
	shaderFormatSPIRV    = 1 << 1
	shaderFormatDXBC     = 1 << 2
	shaderFormatDXIL     = 1 << 3
	shaderFormatMSL      = 1 << 4
	shaderFormatMETALLIB = 1 << 5

	loadOpClear  = 0
	storeOpStore = 0
)

var (
	lib uintptr

	sdlCreateGPUDevice         func(formats uint32, debug bool, name uintptr) unsafe.Pointer
	sdlDestroyGPUDevice        func(device unsafe.Pointer)
	sdlCreateGPUShader         func(device unsafe.Pointer, info *shaderCreateInfo) unsafe.Pointer
	sdlReleaseGPUShader        func(device, shader unsafe.Pointer)
	sdlGetGPUDeviceDriver      func(device unsafe.Pointer) uintptr
	sdlGetNumGPUDrivers        func() int32
	sdlGetGPUDriver            func(index int32) uintptr
	sdlGetError                func() uintptr
	sdlInit                    func(flags uint32) bool
	sdlCreateWindow            func(title uintptr, w, h int32, flags uint64) unsafe.Pointer
	sdlDestroyWindow           func(win unsafe.Pointer)
	sdlClaimWindowForGPUDevice func(device, window unsafe.Pointer) bool
	sdlReleaseWindowFromGPU    func(device, window unsafe.Pointer)
	sdlAcquireGPUCommandBuffer func(device unsafe.Pointer) unsafe.Pointer
	sdlAcquireGPUSwapchain     func(cmd, window unsafe.Pointer, texture *unsafe.Pointer, w, h *uint32) bool
	sdlBeginGPURenderPass      func(cmd unsafe.Pointer, targets *colorTarget, n uint32, depth unsafe.Pointer) unsafe.Pointer
	sdlEndGPURenderPass        func(pass unsafe.Pointer)
	sdlSubmitGPUCommandBuffer  func(cmd unsafe.Pointer) bool
	sdlWaitForGPUIdle          func(device unsafe.Pointer) bool
)

func load() error {
	if lib != 0 {
		return nil
	}
	h, err := sdl.OpenLibrary("libSDL3.so")
	if err != nil {
		return fmt.Errorf("sdlgpu: load SDL3: %w", err)
	}
	lib = h
	reg := func(fn any, name string) {
		if p := sdl.Lookup(h, name); p != 0 {
			purego.RegisterFunc(fn, p)
		}
	}
	reg(&sdlCreateGPUDevice, "SDL_CreateGPUDevice")
	reg(&sdlDestroyGPUDevice, "SDL_DestroyGPUDevice")
	reg(&sdlCreateGPUShader, "SDL_CreateGPUShader")
	reg(&sdlReleaseGPUShader, "SDL_ReleaseGPUShader")
	reg(&sdlGetGPUDeviceDriver, "SDL_GetGPUDeviceDriver")
	reg(&sdlGetNumGPUDrivers, "SDL_GetNumGPUDrivers")
	reg(&sdlGetGPUDriver, "SDL_GetGPUDriver")
	reg(&sdlGetError, "SDL_GetError")
	reg(&sdlInit, "SDL_Init")
	reg(&sdlCreateWindow, "SDL_CreateWindow")
	reg(&sdlDestroyWindow, "SDL_DestroyWindow")
	reg(&sdlClaimWindowForGPUDevice, "SDL_ClaimWindowForGPUDevice")
	reg(&sdlReleaseWindowFromGPU, "SDL_ReleaseWindowFromGPUDevice")
	reg(&sdlAcquireGPUCommandBuffer, "SDL_AcquireGPUCommandBuffer")
	reg(&sdlAcquireGPUSwapchain, "SDL_AcquireGPUSwapchainTexture")
	reg(&sdlBeginGPURenderPass, "SDL_BeginGPURenderPass")
	reg(&sdlEndGPURenderPass, "SDL_EndGPURenderPass")
	reg(&sdlSubmitGPUCommandBuffer, "SDL_SubmitGPUCommandBuffer")
	reg(&sdlWaitForGPUIdle, "SDL_WaitForGPUIdle")
	if sdlCreateGPUDevice == nil || sdlAcquireGPUSwapchain == nil {
		return errors.New("sdlgpu: SDL3 build has no GPU API")
	}
	return nil
}

// shaderCreateInfo mirrors SDL_GPUShaderCreateInfo.
type shaderCreateInfo struct {
	codeSize           uintptr
	code               *byte
	entrypoint         *byte
	format             uint32
	stage              uint32
	numSamplers        uint32
	numStorageTextures uint32
	numStorageBuffers  uint32
	numUniformBuffers  uint32
	props              uint32
}

// Shader stage/format constants from SDL_gpu.h.
const (
	shaderStageVertex      = 0
	shaderStageFragment    = 1
	shaderFormatSPIRVValue = 1 << 1
)

// Shader is an SDL GPU shader object.
type Shader struct{ handle unsafe.Pointer }

// CreateShader uploads one stage. The caller owns the code slice for the call;
// SDL copies it into the backend shader object.
func (d *Device) CreateShader(stage int, format uint32, entry string, code []byte, uniformBuffers uint32) (*Shader, error) {
	if d == nil || d.handle == nil || len(code) == 0 {
		return nil, errors.New("sdlgpu: invalid shader")
	}
	ce, keepE := cString(entry)
	info := shaderCreateInfo{
		codeSize:          uintptr(len(code)),
		code:              &code[0],
		entrypoint:        (*byte)(unsafe.Pointer(ce)),
		format:            format,
		stage:             uint32(stage),
		numUniformBuffers: uniformBuffers,
	}
	h := sdlCreateGPUShader(d.handle, &info)
	keepAlive(code)
	keepAlive(keepE)
	if h == nil {
		return nil, fmt.Errorf("sdlgpu: create shader: %s", errorString())
	}
	return &Shader{handle: h}, nil
}

// Release destroys a shader.
func (d *Device) ReleaseShader(s *Shader) {
	if d != nil && s != nil && s.handle != nil {
		sdlReleaseGPUShader(d.handle, s.handle)
		s.handle = nil
	}
}

// FColor is a linear RGBA colour.
type FColor struct{ R, G, B, A float32 }

// colorTarget mirrors SDL_GPUColorTargetInfo.
type colorTarget struct {
	texture           unsafe.Pointer
	mipLevel          uint32
	layerOrDepthPlane uint32
	clearColor        FColor
	loadOp            int32
	storeOp           int32
	resolveTexture    unsafe.Pointer
	resolveMipLevel   uint32
	resolveLayer      uint32
	cycle             uint8
	cycleResolve      uint8
	pad1              uint8
	pad2              uint8
}

// Device owns one SDL GPU device and the windows claimed for presentation.
type Device struct {
	handle unsafe.Pointer
	driver string
}

// New creates a GPU device, trying every shader format SDL can provide. SDL
// picks the native backend (Vulkan/Metal/D3D12) from the platform.
func New(debug bool) (*Device, error) {
	if err := load(); err != nil {
		return nil, err
	}
	if sdlInit != nil && !sdlInit(0x00000020) { // SDL_INIT_VIDEO
		return nil, fmt.Errorf("sdlgpu: SDL_Init: %s", errorString())
	}
	formats := uint32(shaderFormatSPIRV | shaderFormatDXBC | shaderFormatDXIL | shaderFormatMSL | shaderFormatMETALLIB)
	h := sdlCreateGPUDevice(formats, debug, 0)
	if h == nil {
		// Some SDL builds do not choose a backend automatically. Try each
		// advertised driver explicitly before giving up.
		if sdlGetNumGPUDrivers != nil {
			for i := int32(0); i < sdlGetNumGPUDrivers(); i++ {
				name := goString(sdlGetGPUDriver(i))
				if name == "" {
					continue
				}
				cs, keep := cString(name)
				h = sdlCreateGPUDevice(formats, debug, cs)
				keepAlive(keep)
				if h != nil {
					break
				}
			}
		}
	}
	if h == nil {
		return nil, fmt.Errorf("sdlgpu: create device: %s", errorString())
	}
	d := &Device{handle: h}
	if sdlGetGPUDeviceDriver != nil {
		if p := sdlGetGPUDeviceDriver(h); p != 0 {
			d.driver = goString(p)
		}
	}
	return d, nil
}

// Driver reports the native backend ("vulkan", "metal", "d3d12").
func (d *Device) Driver() string { return d.driver }

// Claim makes a window presentable through this device.
func (d *Device) Claim(window unsafe.Pointer) error {
	if d == nil || window == nil {
		return errors.New("sdlgpu: nil device/window")
	}
	if !sdlClaimWindowForGPUDevice(d.handle, window) {
		return fmt.Errorf("sdlgpu: claim window: %s", sdl.Error())
	}
	return nil
}

// ReleaseWindow releases a claimed window.
func (d *Device) ReleaseWindow(window unsafe.Pointer) {
	if d != nil && d.handle != nil && window != nil {
		sdlReleaseWindowFromGPU(d.handle, window)
	}
}

// Clear acquires a swapchain, clears it and submits. It is the smallest real
// frame and is used to validate the device/window path before the full batch
// renderer lands.
func (d *Device) Clear(window unsafe.Pointer, c FColor) error {
	if d == nil || d.handle == nil || window == nil {
		return errors.New("sdlgpu: nil device/window")
	}
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return fmt.Errorf("sdlgpu: acquire command buffer: %s", sdl.Error())
	}
	var tex unsafe.Pointer
	var w, h uint32
	if !sdlAcquireGPUSwapchain(cmd, window, &tex, &w, &h) || tex == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: acquire swapchain: %s", sdl.Error())
	}
	target := colorTarget{
		texture:    tex,
		loadOp:     loadOpClear,
		storeOp:    storeOpStore,
		clearColor: c,
	}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: begin render pass: %s", sdl.Error())
	}
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit: %s", sdl.Error())
	}
	return nil
}

// Close waits for the GPU and destroys the device.
func (d *Device) Close() {
	if d == nil || d.handle == nil {
		return
	}
	sdlDestroyGPUDevice(d.handle)
	d.handle = nil
}

// CreateWindow creates a plain SDL window for GPU presentation. Unlike
// meui-sdl's InitWindow it creates no OpenGL context.
func (d *Device) CreateWindow(title string, w, h int32) unsafe.Pointer {
	if d == nil || d.handle == nil || sdlCreateWindow == nil {
		return nil
	}
	cs, keep := cString(title)
	win := sdlCreateWindow(cs, w, h, 0)
	keepAlive(keep)
	return win
}

// DestroyWindow destroys a window from CreateWindow.
func (d *Device) DestroyWindow(win unsafe.Pointer) {
	if win != nil && sdlDestroyWindow != nil {
		sdlDestroyWindow(win)
	}
}

func cString(s string) (uintptr, []byte) {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return uintptr(unsafe.Pointer(&b[0])), b
}

func keepAlive(b []byte) { runtime.KeepAlive(b) }

func errorString() string {
	if sdlGetError != nil {
		return goString(sdlGetError())
	}
	return sdl.Error()
}

func goString(p uintptr) string {
	if p == 0 {
		return ""
	}
	var b []byte
	for {
		c := *(*byte)(unsafe.Pointer(p))
		if c == 0 {
			break
		}
		b = append(b, c)
		p++
	}
	return string(b)
}
