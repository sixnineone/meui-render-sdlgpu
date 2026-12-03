package sdlgpu

import (
	"errors"
	"fmt"
	"unsafe"
)

// OffscreenClear creates a color-target texture, clears it in a GPU render
// pass and waits for completion. It validates the native backend on machines
// with no display server and is used by the cross-platform runtime smoke test.
func (d *Device) OffscreenClear(c FColor) error {
	if d == nil || d.handle == nil {
		return errors.New("sdlgpu: nil device")
	}
	info := textureCreateInfo{
		type_: 0, format: 4, usage: 2,
		width: 64, height: 64, layerCount: 1, numLevels: 1,
	}
	tex := sdlCreateGPUTexture(d.handle, &info)
	if tex == nil {
		return fmt.Errorf("sdlgpu: create offscreen texture: %s", errorString())
	}
	defer sdlReleaseGPUTexture(d.handle, tex)
	cmd := sdlAcquireGPUCommandBuffer(d.handle)
	if cmd == nil {
		return fmt.Errorf("sdlgpu: command buffer: %s", errorString())
	}
	target := colorTarget{texture: tex, loadOp: loadOpClear, storeOp: storeOpStore, clearColor: c}
	pass := sdlBeginGPURenderPass(cmd, &target, 1, nil)
	if pass == nil {
		sdlSubmitGPUCommandBuffer(cmd)
		return fmt.Errorf("sdlgpu: begin offscreen pass: %s", errorString())
	}
	sdlEndGPURenderPass(pass)
	if !sdlSubmitGPUCommandBuffer(cmd) {
		return fmt.Errorf("sdlgpu: submit offscreen: %s", errorString())
	}
	if sdlWaitForGPUIdle != nil {
		sdlWaitForGPUIdle(d.handle)
	}
	_ = unsafe.Pointer(nil)
	return nil
}
