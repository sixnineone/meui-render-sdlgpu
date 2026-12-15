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
	"image"
	"image/color"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/golang/freetype/truetype"
	sdl "github.com/sixnineone/meui-sdl"
	"github.com/sixnineone/meui-shaders"
	"github.com/sixnineone/meui/graphics"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

const (
	shaderFormatSPIRV    = 1 << 1
	shaderFormatDXBC     = 1 << 2
	shaderFormatDXIL     = 1 << 3
	shaderFormatMSL      = 1 << 4
	shaderFormatMETALLIB = 1 << 5

	loadOpClear  = 1 // SDL_GPU_LOADOP_CLEAR (0 is LOAD: clear_color ignored)
	storeOpStore = 0
)

var (
	lib uintptr

	sdlCreateGPUDevice            func(formats uint32, debug bool, name uintptr) unsafe.Pointer
	sdlDestroyGPUDevice           func(device unsafe.Pointer)
	sdlCreateGPUShader            func(device unsafe.Pointer, info *shaderCreateInfo) unsafe.Pointer
	sdlReleaseGPUShader           func(device, shader unsafe.Pointer)
	sdlCreateGraphicsPipeline     func(device unsafe.Pointer, info *graphicsPipelineInfo) unsafe.Pointer
	sdlReleaseGraphicsPipeline    func(device, pipeline unsafe.Pointer)
	sdlGetSwapchainFormat         func(device, window unsafe.Pointer) int32
	sdlCreateGPUBuffer            func(device unsafe.Pointer, info *bufferCreateInfo) unsafe.Pointer
	sdlReleaseGPUBuffer           func(device, buffer unsafe.Pointer)
	sdlCreateGPUTransferBuffer    func(device unsafe.Pointer, info *transferBufferCreateInfo) unsafe.Pointer
	sdlReleaseGPUTransferBuffer   func(device, buffer unsafe.Pointer)
	sdlMapGPUTransferBuffer       func(device, transfer unsafe.Pointer, cycle bool) unsafe.Pointer
	sdlUnmapGPUTransferBuffer     func(device, transfer unsafe.Pointer)
	sdlBeginGPUCopyPass           func(cmd unsafe.Pointer) unsafe.Pointer
	sdlEndGPUCopyPass             func(pass unsafe.Pointer)
	sdlUploadToGPUBuffer          func(cmd unsafe.Pointer, src *transferBufferLocation, dst *bufferRegion, cycle bool)
	sdlBindGPUVertexBuffers       func(pass unsafe.Pointer, first uint32, bindings *bufferBinding, count uint32)
	sdlPushGPUVertexUniformData   func(cmd unsafe.Pointer, slot uint32, data unsafe.Pointer, size uint32)
	sdlPushGPUFragmentUniformData func(cmd unsafe.Pointer, slot uint32, data unsafe.Pointer, size uint32)
	sdlCreateGPUTexture           func(device unsafe.Pointer, info *textureCreateInfo) unsafe.Pointer
	sdlReleaseGPUTexture          func(device, texture unsafe.Pointer)
	sdlCreateGPUSampler           func(device unsafe.Pointer, info *samplerCreateInfo) unsafe.Pointer
	sdlReleaseGPUSampler          func(device, sampler unsafe.Pointer)
	sdlBindGPUFragmentSamplers    func(pass unsafe.Pointer, first uint32, bindings *textureSamplerBinding, count uint32)
	sdlUploadToGPUTexture         func(pass unsafe.Pointer, src *textureTransferInfo, dst *textureRegion, cycle bool)
	sdlDownloadFromGPUTexture     func(pass unsafe.Pointer, src *textureRegion, dst *textureTransferInfo)
	sdlClearError                 func()
	sdlSetGPUViewport             func(pass unsafe.Pointer, vp *gpuViewport)
	sdlSetGPUScissor              func(pass unsafe.Pointer, x, y, w, h int32)
	sdlDrawGPUPrimitives          func(pass unsafe.Pointer, verts, instances, firstVertex, firstInstance uint32)
	sdlBindGraphicsPipeline       func(pass, pipeline unsafe.Pointer)
	sdlGetGPUDeviceDriver         func(device unsafe.Pointer) uintptr
	sdlGetNumGPUDrivers           func() int32
	sdlGetGPUDriver               func(index int32) uintptr
	sdlGetError                   func() uintptr
	sdlInit                       func(flags uint32) bool
	sdlCreateWindow               func(title uintptr, w, h int32, flags uint64) unsafe.Pointer
	sdlDestroyWindow              func(win unsafe.Pointer)
	sdlClaimWindowForGPUDevice    func(device, window unsafe.Pointer) bool
	sdlReleaseWindowFromGPU       func(device, window unsafe.Pointer)
	sdlAcquireGPUCommandBuffer    func(device unsafe.Pointer) unsafe.Pointer
	sdlAcquireGPUSwapchain        func(cmd, window unsafe.Pointer, texture *unsafe.Pointer, w, h *uint32) bool
	sdlBeginGPURenderPass         func(cmd unsafe.Pointer, targets *colorTarget, n uint32, depth unsafe.Pointer) unsafe.Pointer
	sdlEndGPURenderPass           func(pass unsafe.Pointer)
	sdlSubmitGPUCommandBuffer     func(cmd unsafe.Pointer) bool
	sdlWaitForGPUIdle             func(device unsafe.Pointer) bool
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
	reg(&sdlCreateGraphicsPipeline, "SDL_CreateGPUGraphicsPipeline")
	reg(&sdlReleaseGraphicsPipeline, "SDL_ReleaseGPUGraphicsPipeline")
	reg(&sdlGetSwapchainFormat, "SDL_GetGPUSwapchainTextureFormat")
	reg(&sdlCreateGPUBuffer, "SDL_CreateGPUBuffer")
	reg(&sdlReleaseGPUBuffer, "SDL_ReleaseGPUBuffer")
	reg(&sdlCreateGPUTransferBuffer, "SDL_CreateGPUTransferBuffer")
	reg(&sdlReleaseGPUTransferBuffer, "SDL_ReleaseGPUTransferBuffer")
	reg(&sdlMapGPUTransferBuffer, "SDL_MapGPUTransferBuffer")
	reg(&sdlUnmapGPUTransferBuffer, "SDL_UnmapGPUTransferBuffer")
	reg(&sdlBeginGPUCopyPass, "SDL_BeginGPUCopyPass")
	reg(&sdlEndGPUCopyPass, "SDL_EndGPUCopyPass")
	reg(&sdlUploadToGPUBuffer, "SDL_UploadToGPUBuffer")
	reg(&sdlBindGPUVertexBuffers, "SDL_BindGPUVertexBuffers")
	reg(&sdlPushGPUVertexUniformData, "SDL_PushGPUVertexUniformData")
	reg(&sdlPushGPUFragmentUniformData, "SDL_PushGPUFragmentUniformData")
	reg(&sdlCreateGPUTexture, "SDL_CreateGPUTexture")
	reg(&sdlReleaseGPUTexture, "SDL_ReleaseGPUTexture")
	reg(&sdlCreateGPUSampler, "SDL_CreateGPUSampler")
	reg(&sdlReleaseGPUSampler, "SDL_ReleaseGPUSampler")
	reg(&sdlBindGPUFragmentSamplers, "SDL_BindGPUFragmentSamplers")
	reg(&sdlUploadToGPUTexture, "SDL_UploadToGPUTexture")
	reg(&sdlDownloadFromGPUTexture, "SDL_DownloadFromGPUTexture")
	reg(&sdlClearError, "SDL_ClearError")
	reg(&sdlSetGPUViewport, "SDL_SetGPUViewport")
	reg(&sdlSetGPUScissor, "SDL_SetGPUScissor")
	reg(&sdlDrawGPUPrimitives, "SDL_DrawGPUPrimitives")
	reg(&sdlBindGraphicsPipeline, "SDL_BindGPUGraphicsPipeline")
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
	return d.CreateShaderWithSamplers(stage, format, entry, code, 0, uniformBuffers)
}

// CreateShaderWithSamplers is CreateShader with an explicit sampler count.
func (d *Device) CreateShaderWithSamplers(stage int, format uint32, entry string, code []byte, samplers, uniformBuffers uint32) (*Shader, error) {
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
		numSamplers:       samplers,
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

// --- graphics pipeline ABI -------------------------------------------------

type vertexBufferDescription struct {
	slot             uint32
	pitch            uint32
	inputRate        int32
	instanceStepRate uint32
}

type vertexAttribute struct {
	location   uint32
	bufferSlot uint32
	format     int32
	offset     uint32
}

type vertexInputState struct {
	buffers       *vertexBufferDescription
	numBuffers    uint32
	attributes    *vertexAttribute
	numAttributes uint32
}

type rasterizerState struct {
	fillMode          int32
	cullMode          int32
	frontFace         int32
	depthBiasConstant float32
	depthBiasClamp    float32
	depthBiasSlope    float32
	enableDepthBias   uint8
	enableDepthClip   uint8
	pad1              uint8
	pad2              uint8
}

type multisampleState struct {
	sampleCount           int32
	sampleMask            uint32
	enableMask            uint8
	enableAlphaToCoverage uint8
	pad2                  uint8
	pad3                  uint8
}

type stencilOpState struct {
	failOp    int32
	passOp    int32
	depthFail int32
	compareOp int32
}

type depthStencilState struct {
	compareOp        int32
	back             stencilOpState
	front            stencilOpState
	compareMask      uint8
	writeMask        uint8
	enableDepthTest  uint8
	enableDepthWrite uint8
	enableStencil    uint8
	pad1             uint8
	pad2             uint8
	pad3             uint8
}

type blendState struct {
	srcColor    int32
	dstColor    int32
	colorOp     int32
	srcAlpha    int32
	dstAlpha    int32
	alphaOp     int32
	colorWrite  uint32
	enableBlend uint8
	enableWrite uint8
	pad1        uint8
	pad2        uint8
}

type colorTargetDescription struct {
	format int32
	blend  blendState
}

type targetInfo struct {
	targets     *colorTargetDescription
	numTargets  uint32
	depthFormat int32
	hasDepth    uint8
	pad1        uint8
	pad2        uint8
	pad3        uint8
}

type graphicsPipelineInfo struct {
	vertexShader   unsafe.Pointer
	fragmentShader unsafe.Pointer
	vertexInput    vertexInputState
	primitiveType  int32
	rasterizer     rasterizerState
	multisample    multisampleState
	depthStencil   depthStencilState
	target         targetInfo
	props          uint32
}

// Pipeline is an SDL GPU graphics pipeline.
type Pipeline struct{ handle unsafe.Pointer }

// CreatePipeline builds a pipeline for the tri shader layout.
func (d *Device) CreatePipeline(vs, fs *Shader, window unsafe.Pointer) (*Pipeline, error) {
	attrs := []vertexAttribute{
		{location: 0, bufferSlot: 0, format: 10, offset: 0},  // float2 pos
		{location: 1, bufferSlot: 0, format: 11, offset: 8},  // float3 bary
		{location: 2, bufferSlot: 0, format: 12, offset: 20}, // float4 color
		{location: 3, bufferSlot: 0, format: 10, offset: 36}, // float2 clipMin
		{location: 4, bufferSlot: 0, format: 10, offset: 44}, // float2 clipMax
	}
	return d.createPipeline(vs, fs, window, attrs, 52)
}

// CreateRectPipeline builds a pipeline for rect.vert/frag: one float2 vertex.
func (d *Device) CreateRectPipeline(vs, fs *Shader, window unsafe.Pointer) (*Pipeline, error) {
	return d.createPipeline(vs, fs, window, []vertexAttribute{
		{location: 0, bufferSlot: 0, format: 10, offset: 0},
	}, 8)
}

func (d *Device) createPipeline(vs, fs *Shader, window unsafe.Pointer, attrs []vertexAttribute, pitch uint32) (*Pipeline, error) {
	if d == nil || d.handle == nil || vs == nil || fs == nil || window == nil {
		return nil, errors.New("sdlgpu: invalid pipeline")
	}
	format := sdlGetSwapchainFormat(d.handle, window)
	if format <= 0 {
		return nil, fmt.Errorf("sdlgpu: unknown swapchain format: %s", errorString())
	}
	desc := vertexBufferDescription{slot: 0, pitch: pitch, inputRate: 0}
	colors := []colorTargetDescription{{format: format}}
	info := graphicsPipelineInfo{
		vertexShader:   vs.handle,
		fragmentShader: fs.handle,
		vertexInput: vertexInputState{
			buffers: &desc, numBuffers: 1,
			attributes: &attrs[0], numAttributes: uint32(len(attrs)),
		},
		primitiveType: 0,
		rasterizer:    rasterizerState{fillMode: 0, cullMode: 0, frontFace: 0, enableDepthClip: 1},
		multisample:   multisampleState{sampleCount: 0},
		target:        targetInfo{targets: &colors[0], numTargets: 1},
	}
	h := sdlCreateGraphicsPipeline(d.handle, &info)
	if h == nil {
		return nil, fmt.Errorf("sdlgpu: create pipeline: %s", errorString())
	}
	return &Pipeline{handle: h}, nil
}

// Release destroys a pipeline.
func (d *Device) ReleasePipeline(p *Pipeline) {
	if d != nil && p != nil && p.handle != nil {
		sdlReleaseGraphicsPipeline(d.handle, p.handle)
		p.handle = nil
	}
}

type bufferCreateInfo struct {
	usage uint32
	size  uint32
	props uint32
}

type transferBufferCreateInfo struct {
	usage uint32
	size  uint32
	props uint32
}

type transferBufferLocation struct {
	transfer unsafe.Pointer
	offset   uint32
}

type bufferRegion struct {
	buffer unsafe.Pointer
	offset uint32
	size   uint32
}

type bufferBinding struct {
	buffer unsafe.Pointer
	offset uint32
}

type textureCreateInfo struct {
	type_       int32
	format      int32
	usage       uint32
	width       uint32
	height      uint32
	layerCount  uint32
	numLevels   uint32
	sampleCount int32
	props       uint32
}

type samplerCreateInfo struct {
	minFilter        int32
	magFilter        int32
	mipmapMode       int32
	addressU         int32
	addressV         int32
	addressW         int32
	mipLODBias       float32
	maxAnisotropy    float32
	compareOp        int32
	minLOD           float32
	maxLOD           float32
	enableAnisotropy uint8
	enableCompare    uint8
	pad1             uint8
	pad2             uint8
	props            uint32
}

type textureSamplerBinding struct {
	texture unsafe.Pointer
	sampler unsafe.Pointer
}

type Texture struct {
	handle        unsafe.Pointer
	width, height uint32
}

type textureTransferInfo struct {
	transfer     unsafe.Pointer
	offset       uint32
	pixelsPerRow uint32
	padding      uint32
}

type textureRegion struct {
	texture unsafe.Pointer
	mip     uint32
	layer   uint32
	x, y, z uint32
	w, h, d uint32
}
type Sampler struct{ handle unsafe.Pointer }

// FColor is a linear RGBA colour.
type FColor struct{ R, G, B, A float32 }

// gpuViewport mirrors SDL_GPUViewport.
type gpuViewport struct {
	x, y, w, h float32
	minDepth   float32
	maxDepth   float32
}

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

// Buffer is a GPU vertex or uniform buffer.
type Buffer struct{ handle unsafe.Pointer }

// NewBuffer uploads bytes into a GPU buffer with the given usage flags.
func (d *Device) NewBuffer(usage uint32, data []byte) (*Buffer, error) {
	if d == nil || d.handle == nil || len(data) == 0 {
		return nil, errors.New("sdlgpu: empty buffer")
	}
	info := bufferCreateInfo{usage: usage, size: uint32(len(data))}
	b := sdlCreateGPUBuffer(d.handle, &info)
	if b == nil {
		return nil, fmt.Errorf("sdlgpu: create buffer: %s", errorString())
	}
	tinfo := transferBufferCreateInfo{usage: 0, size: uint32(len(data))} // UPLOAD
	t := sdlCreateGPUTransferBuffer(d.handle, &tinfo)
	if t == nil {
		sdlReleaseGPUBuffer(d.handle, b)
		return nil, fmt.Errorf("sdlgpu: create transfer: %s", errorString())
	}
	p := sdlMapGPUTransferBuffer(d.handle, t, false)
	copy(unsafe.Slice((*byte)(p), len(data)), data)
	sdlUnmapGPUTransferBuffer(d.handle, t)
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return nil, fmt.Errorf("sdlgpu: upload command buffer: %s", errorString())
	}
	cp := sdlBeginGPUCopyPass(cmd)
	if cp == nil {
		return nil, fmt.Errorf("sdlgpu: copy pass: %s", errorString())
	}
	src := transferBufferLocation{transfer: t}
	dst := bufferRegion{buffer: b, size: uint32(len(data))}
	sdlUploadToGPUBuffer(cp, &src, &dst, false)
	sdlEndGPUCopyPass(cp)
	sdlSubmitGPUCommandBuffer(cmd)
	sdlReleaseGPUTransferBuffer(d.handle, t)
	return &Buffer{handle: b}, nil
}

// Release destroys a buffer.
func (d *Device) ReleaseBuffer(b *Buffer) {
	if d != nil && b != nil && b.handle != nil {
		sdlReleaseGPUBuffer(d.handle, b.handle)
		b.handle = nil
	}
}

// DrawTriangle presents a single triangle using the tri shader. It is the
// first end-to-end shader/pipeline/vertex/uniform draw.
func (d *Device) DrawTriangle(window unsafe.Pointer, p *Pipeline, vb *Buffer, uniform []float32) error {
	if d == nil || p == nil || vb == nil || len(uniform) == 0 || window == nil {
		return errors.New("sdlgpu: invalid draw state")
	}
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return fmt.Errorf("sdlgpu: command buffer: %s", errorString())
	}
	var tex unsafe.Pointer
	var w, h uint32
	if !sdlAcquireGPUSwapchain(cmd, window, &tex, &w, &h) || tex == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: swapchain: %s", errorString())
	}
	target := colorTarget{texture: tex, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{0.05, 0.05, 0.08, 1}}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return errors.New("sdlgpu: pass")
	}
	sdlBindGraphicsPipeline(pass, p.handle)
	vbnd := bufferBinding{buffer: vb.handle}
	sdlBindGPUVertexBuffers(pass, 0, &vbnd, 1)
	// SDL_GPU uses push uniforms, not bound uniform buffers. The WGSL UBO is
	// still declared in set 2; slot 0 is pushed for each stage.
	sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&uniform[0]), uint32(len(uniform)*4))
	sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&uniform[0]), uint32(len(uniform)*4))
	sdlDrawGPUPrimitives(pass, 3, 1, 0, 0)
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit: %s", errorString())
	}
	return nil
}

// DrawRect presents a solid rectangle with the rect pipeline.
func (d *Device) DrawRect(window unsafe.Pointer, p *Pipeline, x, y, w, h float32, color [4]float32) error {
	if d == nil || p == nil || window == nil {
		return errors.New("sdlgpu: invalid rect state")
	}
	quad := []float32{-0.5, -0.5, 0.5, -0.5, 0.5, 0.5, -0.5, -0.5, 0.5, 0.5, -0.5, 0.5}
	vb, err := d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&quad[0])), len(quad)*4))
	if err != nil {
		return err
	}
	defer d.ReleaseBuffer(vb)
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return fmt.Errorf("sdlgpu: command buffer: %s", errorString())
	}
	var tex unsafe.Pointer
	var sw, sh uint32
	if !sdlAcquireGPUSwapchain(cmd, window, &tex, &sw, &sh) || tex == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: swapchain: %s", errorString())
	}
	target := colorTarget{texture: tex, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{0.05, 0.05, 0.08, 1}}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return errors.New("sdlgpu: pass")
	}
	sdlBindGraphicsPipeline(pass, p.handle)
	vbnd := bufferBinding{buffer: vb.handle}
	sdlBindGPUVertexBuffers(pass, 0, &vbnd, 1)
	vu := []float32{x + w/2, y + h/2, w, h, float32(sw), float32(sh), 0, 0}
	fu := []float32{color[0], color[1], color[2], color[3], color[0], color[1], color[2], color[3], 0, 0, 0, 0}
	sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&vu[0]), uint32(len(vu)*4))
	sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&fu[0]), uint32(len(fu)*4))
	sdlDrawGPUPrimitives(pass, 6, 1, 0, 0)
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit: %s", errorString())
	}
	return nil
}

// CreateSDFPipeline builds the 16-attribute SDF pipeline. It is paired with the
// simplified solid SDF fragment (no textures or clip loop).
func (d *Device) CreateSDFPipeline(vs, fs *Shader, window unsafe.Pointer) (*Pipeline, error) {
	attrs := []vertexAttribute{
		{location: 0, bufferSlot: 0, format: 10, offset: 0},
		{location: 1, bufferSlot: 0, format: 10, offset: 8},
		{location: 2, bufferSlot: 0, format: 10, offset: 16},
		{location: 3, bufferSlot: 0, format: 9, offset: 24},
		{location: 4, bufferSlot: 0, format: 9, offset: 28},
		{location: 5, bufferSlot: 0, format: 9, offset: 32},
		{location: 6, bufferSlot: 0, format: 12, offset: 36},
		{location: 7, bufferSlot: 0, format: 10, offset: 52},
		{location: 8, bufferSlot: 0, format: 10, offset: 60},
		{location: 9, bufferSlot: 0, format: 10, offset: 68},
		{location: 10, bufferSlot: 0, format: 9, offset: 76},
		{location: 11, bufferSlot: 0, format: 9, offset: 80},
		{location: 12, bufferSlot: 0, format: 9, offset: 84},
		{location: 13, bufferSlot: 0, format: 10, offset: 88},
		{location: 14, bufferSlot: 0, format: 12, offset: 96},
		{location: 15, bufferSlot: 0, format: 12, offset: 112},
	}
	return d.createPipeline(vs, fs, window, attrs, 128)
}

// DrawSDFRect presents one solid rounded rectangle through the simplified SDF
// shader.
func (d *Device) DrawSDFRect(window unsafe.Pointer, p *Pipeline, radius, x, y, w, h float32, color [4]float32) error {
	if d == nil || p == nil || window == nil {
		return errors.New("sdlgpu: invalid sdf state")
	}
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
		return fmt.Errorf("sdlgpu: command buffer: %s", errorString())
	}
	var swap unsafe.Pointer
	var sw, sh uint32
	if !sdlAcquireGPUSwapchain(cmd, window, &swap, &sw, &sh) || swap == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: swapchain: %s", errorString())
	}
	target := colorTarget{texture: swap, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{0.05, 0.05, 0.08, 1}}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return errors.New("sdlgpu: pass")
	}
	sdlBindGraphicsPipeline(pass, p.handle)
	vbnd := bufferBinding{buffer: vb.handle}
	sdlBindGPUVertexBuffers(pass, 0, &vbnd, 1)
	u := make([]float32, 100)
	u[0], u[1] = float32(sw), float32(sh)
	sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
	sdlDrawGPUPrimitives(pass, 6, 1, 0, 0)
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit: %s", errorString())
	}
	return nil
}

// CreateRenderTargetTexture creates a texture usable as a color
// render target (and for later sampling/download). Rendering into a
// sampler-only texture crashes the Vulkan driver — never do that.
// format is an SDL_GPUTextureFormat; 0 selects R8G8B8A8_UNORM (4).
func (d *Device) CreateRenderTargetTexture(w, h uint32) (*Texture, error) {
	return d.CreateRenderTargetTextureFormat(w, h, 4)
}

// CreateRenderTargetTextureFormat is CreateRenderTargetTexture with
// an explicit texture format. Pipelines are format-bound: an
// offscreen target must use the same format the pipelines were built
// for (the swapchain format) or draws silently produce nothing.
func (d *Device) CreateRenderTargetTextureFormat(w, h uint32, format uint32) (*Texture, error) {
	if d == nil || d.handle == nil || w == 0 || h == 0 {
		return nil, errors.New("sdlgpu: invalid texture")
	}
	if format == 0 {
		format = 4
	}
	// SDL_GPU_TEXTUREUSAGE_SAMPLER(1) | SDL_GPU_TEXTUREUSAGE_COLOR_TARGET(2)
	info := textureCreateInfo{type_: 0, format: int32(format), usage: 1 | 2, width: w, height: h, layerCount: 1, numLevels: 1}
	hnd := sdlCreateGPUTexture(d.handle, &info)
	if hnd == nil {
		return nil, fmt.Errorf("sdlgpu: create render target: %s", errorString())
	}
	return &Texture{handle: hnd, width: w, height: h}, nil
}

// CreateTexture2D creates an uninitialised sampled 2D texture.
func (d *Device) CreateTexture2D(w, h uint32) (*Texture, error) {
	if d == nil || d.handle == nil || w == 0 || h == 0 {
		return nil, errors.New("sdlgpu: invalid texture")
	}
	info := textureCreateInfo{type_: 0, format: 4, usage: 1, width: w, height: h, layerCount: 1, numLevels: 1}
	hnd := sdlCreateGPUTexture(d.handle, &info)
	if hnd == nil {
		return nil, fmt.Errorf("sdlgpu: create texture: %s", errorString())
	}
	return &Texture{handle: hnd, width: w, height: h}, nil
}

// UploadRGBA uploads tightly packed RGBA8 pixels into a 2D texture.
func (d *Device) UploadRGBA(t *Texture, pixels []byte) error {
	if d == nil || t == nil || t.handle == nil || len(pixels) < int(t.width*t.height*4) {
		return errors.New("sdlgpu: invalid texture upload")
	}
	tb := sdlCreateGPUTransferBuffer(d.handle, &transferBufferCreateInfo{usage: 0, size: uint32(len(pixels))})
	if tb == nil {
		return fmt.Errorf("sdlgpu: transfer: %s", errorString())
	}
	defer sdlReleaseGPUTransferBuffer(d.handle, tb)
	p := sdlMapGPUTransferBuffer(d.handle, tb, false)
	copy(unsafe.Slice((*byte)(p), len(pixels)), pixels)
	sdlUnmapGPUTransferBuffer(d.handle, tb)
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	cp := sdlBeginGPUCopyPass(cmd)
	src := textureTransferInfo{transfer: tb, pixelsPerRow: t.width}
	dst := textureRegion{texture: t.handle, w: t.width, h: t.height, d: 1}
	sdlUploadToGPUTexture(cp, &src, &dst, false)
	sdlEndGPUCopyPass(cp)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: upload submit: %s", errorString())
	}
	return nil
}

// DownloadRGBA reads a texture back into RGBA bytes (top row first).
// Used by RenderOffscreen. The texture must have been rendered to and
// the submitting command buffer completed (caller waits for idle).
func (d *Device) DownloadRGBA(t *Texture) ([]byte, error) {
	if d == nil || t == nil || t.handle == nil {
		return nil, errors.New("sdlgpu: invalid texture download")
	}
	if sdlDownloadFromGPUTexture == nil {
		return nil, errors.New("sdlgpu: SDL_DownloadFromGPUTexture unavailable")
	}
	size := int(t.width * t.height * 4)
	tb := sdlCreateGPUTransferBuffer(d.handle, &transferBufferCreateInfo{usage: 1, size: uint32(size)})
	if tb == nil {
		return nil, fmt.Errorf("sdlgpu: transfer: %s", errorString())
	}
	defer sdlReleaseGPUTransferBuffer(d.handle, tb)
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return nil, fmt.Errorf("sdlgpu: download cmd: %s", errorString())
	}
	cp := sdlBeginGPUCopyPass(cmd)
	src := textureRegion{texture: t.handle, w: t.width, h: t.height, d: 1}
	dst := textureTransferInfo{transfer: tb, pixelsPerRow: t.width}
	sdlDownloadFromGPUTexture(cp, &src, &dst)
	sdlEndGPUCopyPass(cp)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return nil, fmt.Errorf("sdlgpu: download submit: %s", errorString())
	}
	if sdlWaitForGPUIdle != nil {
		sdlWaitForGPUIdle(d.handle)
	}
	p := sdlMapGPUTransferBuffer(d.handle, tb, false)
	if p == nil {
		return nil, fmt.Errorf("sdlgpu: map download: %s", errorString())
	}
	out := make([]byte, size)
	copy(out, unsafe.Slice((*byte)(p), size))
	sdlUnmapGPUTransferBuffer(d.handle, tb)
	return out, nil
}

func (d *Device) ReleaseTexture(t *Texture) {
	if d != nil && t != nil && t.handle != nil {
		sdlReleaseGPUTexture(d.handle, t.handle)
		t.handle = nil
	}
}

// CreateNearestSampler creates a clamp-to-edge nearest sampler.
func (d *Device) CreateNearestSampler() (*Sampler, error) {
	if d == nil || d.handle == nil {
		return nil, errors.New("sdlgpu: invalid device")
	}
	info := samplerCreateInfo{addressU: 2, addressV: 2, addressW: 2, maxAnisotropy: 1, maxLOD: 32}
	h := sdlCreateGPUSampler(d.handle, &info)
	if h == nil {
		return nil, fmt.Errorf("sdlgpu: create sampler: %s", errorString())
	}
	return &Sampler{handle: h}, nil
}

func (d *Device) ReleaseSampler(s *Sampler) {
	if d != nil && s != nil && s.handle != nil {
		sdlReleaseGPUSampler(d.handle, s.handle)
		s.handle = nil
	}
}

// CreateTextPipeline builds the glyph atlas pipeline (5 vertex attributes).
func (d *Device) CreateTextPipeline(vs, fs *Shader, window unsafe.Pointer) (*Pipeline, error) {
	attrs := []vertexAttribute{
		{location: 0, bufferSlot: 0, format: 10, offset: 0},
		{location: 1, bufferSlot: 0, format: 10, offset: 8},
		{location: 2, bufferSlot: 0, format: 12, offset: 16},
		{location: 3, bufferSlot: 0, format: 10, offset: 32},
		{location: 4, bufferSlot: 0, format: 10, offset: 40},
	}
	return d.createPipeline(vs, fs, window, attrs, 48)
}

// CreateRectClipPipeline builds the rectclip pipeline: pos2 +
// clipRange2 (pitch 16), shaders carry the plane discard.
func (d *Device) CreateRectClipPipeline(vs, fs *Shader, window unsafe.Pointer) (*Pipeline, error) {
	return d.createPipeline(vs, fs, window, []vertexAttribute{
		{location: 0, bufferSlot: 0, format: 10, offset: 0},
		{location: 1, bufferSlot: 0, format: 10, offset: 8},
	}, 16)
}

// CreateTextClipPipeline builds the textclip pipeline: text layout
// plus clipRange2 at location 5 (pitch 56 = 14 floats).
func (d *Device) CreateTextClipPipeline(vs, fs *Shader, window unsafe.Pointer) (*Pipeline, error) {
	return d.createPipeline(vs, fs, window, []vertexAttribute{
		{location: 0, bufferSlot: 0, format: 10, offset: 0},
		{location: 1, bufferSlot: 0, format: 10, offset: 8},
		{location: 2, bufferSlot: 0, format: 12, offset: 16},
		{location: 3, bufferSlot: 0, format: 10, offset: 32},
		{location: 4, bufferSlot: 0, format: 10, offset: 40},
		{location: 5, bufferSlot: 0, format: 10, offset: 48},
	}, 56)
}

// DrawTextQuad presents one textured quad through the text shader. With a
// dummy atlas this validates the sampler path; real glyph uploads come next.
func (d *Device) DrawTextQuad(window unsafe.Pointer, p *Pipeline, tex *Texture, samp *Sampler, x, y, w, h float32, color [4]float32) error {
	if d == nil || p == nil || tex == nil || samp == nil || window == nil {
		return errors.New("sdlgpu: invalid text state")
	}
	verts := []float32{
		x, y, 0, 0, color[0], color[1], color[2], color[3], 0, 0, float32(w), float32(h),
		x + w, y, 1, 0, color[0], color[1], color[2], color[3], 0, 0, float32(w), float32(h),
		x + w, y + h, 1, 1, color[0], color[1], color[2], color[3], 0, 0, float32(w), float32(h),
		x, y, 0, 0, color[0], color[1], color[2], color[3], 0, 0, float32(w), float32(h),
		x + w, y + h, 1, 1, color[0], color[1], color[2], color[3], 0, 0, float32(w), float32(h),
		x, y + h, 0, 1, color[0], color[1], color[2], color[3], 0, 0, float32(w), float32(h),
	}
	vb, err := d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&verts[0])), len(verts)*4))
	if err != nil {
		return err
	}
	defer d.ReleaseBuffer(vb)
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return fmt.Errorf("sdlgpu: command buffer: %s", errorString())
	}
	var swap unsafe.Pointer
	var sw, sh uint32
	if !sdlAcquireGPUSwapchain(cmd, window, &swap, &sw, &sh) || swap == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: swapchain: %s", errorString())
	}
	target := colorTarget{texture: swap, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{0.05, 0.05, 0.08, 1}}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return errors.New("sdlgpu: pass")
	}
	sdlBindGraphicsPipeline(pass, p.handle)
	vbnd := bufferBinding{buffer: vb.handle}
	sdlBindGPUVertexBuffers(pass, 0, &vbnd, 1)
	binding := textureSamplerBinding{texture: tex.handle, sampler: samp.handle}
	sdlBindGPUFragmentSamplers(pass, 0, &binding, 1)
	u := []float32{float32(sw), float32(sh), 0, 0}
	sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
	sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
	sdlDrawGPUPrimitives(pass, 6, 1, 0, 0)
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit: %s", errorString())
	}
	return nil
}

// DrawString rasterises a string with the core graphics font, uploads the
// result as an RGBA texture and draws it through the text pipeline. This is the
// CPU-rasterised path used until a shared glyph atlas lands.
func (d *Device) DrawString(window unsafe.Pointer, p *Pipeline, x, y float32, text string, f graphics.Font, col graphics.Color) error {
	if d == nil || p == nil || window == nil || text == "" || f == nil || f.Font() == nil {
		return errors.New("sdlgpu: invalid text")
	}
	face := truetype.NewFace(f.Font(), &truetype.Options{Size: float64(f.Size()) * 1.25})
	defer face.Close()
	advance := font.MeasureString(face, text)
	metrics := face.Metrics()
	w := int(advance.Ceil()) + 2
	h := int((metrics.Ascent + metrics.Descent).Ceil()) + 2
	if w <= 2 || h <= 2 {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	drawer := font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(color.White),
		Face: face,
		Dot:  fixed.P(1, 1+metrics.Ascent.Ceil()),
	}
	drawer.DrawString(text)
	tex, err := d.CreateTexture2D(uint32(w), uint32(h))
	if err != nil {
		return err
	}
	defer d.ReleaseTexture(tex)
	if err := d.UploadRGBA(tex, img.Pix); err != nil {
		return err
	}
	r := uint8(col >> 24)
	g := uint8(col >> 16)
	b := uint8(col >> 8)
	a := uint8(col)
	return d.drawTextureQuad(window, p, tex, float32(x), float32(y), float32(w), float32(h), [4]float32{float32(r) / 255, float32(g) / 255, float32(b) / 255, float32(a) / 255})
}

func (d *Device) drawTextureQuad(window unsafe.Pointer, p *Pipeline, tex *Texture, x, y, w, h float32, c [4]float32) error {
	verts := []float32{
		x, y, 0, 0, c[0], c[1], c[2], c[3], 0, 0, x + w, y + h,
		x + w, y, 1, 0, c[0], c[1], c[2], c[3], 0, 0, x + w, y + h,
		x + w, y + h, 1, 1, c[0], c[1], c[2], c[3], 0, 0, x + w, y + h,
		x, y, 0, 0, c[0], c[1], c[2], c[3], 0, 0, x + w, y + h,
		x + w, y + h, 1, 1, c[0], c[1], c[2], c[3], 0, 0, x + w, y + h,
		x, y + h, 0, 1, c[0], c[1], c[2], c[3], 0, 0, x + w, y + h,
	}
	vb, err := d.NewBuffer(1, unsafe.Slice((*byte)(unsafe.Pointer(&verts[0])), len(verts)*4))
	if err != nil {
		return err
	}
	defer d.ReleaseBuffer(vb)
	samp, err := d.CreateNearestSampler()
	if err != nil {
		return err
	}
	defer d.ReleaseSampler(samp)
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return fmt.Errorf("sdlgpu: command buffer: %s", errorString())
	}
	var swap unsafe.Pointer
	var sw, sh uint32
	if !sdlAcquireGPUSwapchain(cmd, window, &swap, &sw, &sh) || swap == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: swapchain: %s", errorString())
	}
	target := colorTarget{texture: swap, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: FColor{0.05, 0.05, 0.08, 1}}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return errors.New("sdlgpu: pass")
	}
	sdlBindGraphicsPipeline(pass, p.handle)
	vbnd := bufferBinding{buffer: vb.handle}
	sdlBindGPUVertexBuffers(pass, 0, &vbnd, 1)
	binding := textureSamplerBinding{texture: tex.handle, sampler: samp.handle}
	sdlBindGPUFragmentSamplers(pass, 0, &binding, 1)
	u := []float32{float32(sw), float32(sh), 0, 0}
	sdlPushGPUVertexUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
	sdlPushGPUFragmentUniformData(cmd, 0, unsafe.Pointer(&u[0]), uint32(len(u)*4))
	sdlDrawGPUPrimitives(pass, 6, 1, 0, 0)
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit: %s", errorString())
	}
	return nil
}

// ShaderTarget reports the shader directory and SDL shader format for the
// native driver. It is how callers pick MSL, DXIL or SPIR-V without a platform
// build tag.
func (d *Device) ShaderTarget() (dir string, format uint32) {
	if d == nil {
		return "spirv", shaderFormatSPIRVValue
	}
	switch d.driver {
	case "metal":
		return "msl", shaderFormatMSL
	case "d3d12":
		return "dxil", shaderFormatDXIL
	default:
		return "spirv", shaderFormatSPIRVValue
	}
}

// CreateShaderFromLibrary reads one stage from meui-shaders for the native
// driver and creates the SDL shader. Entry points are vs_main/fs_main.
func (d *Device) CreateShaderFromLibrary(stage int, base string, samplers, uniforms uint32) (*Shader, error) {
	dir, format := d.ShaderTarget()
	ext := ".spv"
	if dir == "msl" {
		ext = ".metal"
	} else if dir == "dxil" {
		ext = ".dxil"
	}
	code, err := shaders.Read(dir, base+ext)
	if err != nil {
		return nil, err
	}
	entry := "vs_main"
	if stage == shaderStageFragment {
		entry = "fs_main"
	}
	return d.CreateShaderWithSamplers(stage, format, entry, code, samplers, uniforms)
}

// clearSDLError resets SDL's last-error string (debug probes).
func clearSDLError() {
	if sdlClearError != nil {
		sdlClearError()
	}
}
