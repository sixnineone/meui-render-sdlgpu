# Desktop hosts

`cmd/canvas-demo` is a complete MeUI Canvas host. Cross-build it from Linux:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o build/canvas-demo.exe ./cmd/canvas-demo
GOOS=darwin  GOARCH=arm64 CGO_ENABLED=0 go build -o build/canvas-demo ./cmd/canvas-demo
```

Runtime requirements:

- Windows: `SDL3.dll` next to the executable (from SDL3 3.4.x).
- macOS: `libSDL3.dylib` in the app bundle or on `DYLD_LIBRARY_PATH`.
- Linux: `libSDL3.so` plus a Vulkan or supported SDL GPU driver.

The Windows/macOS binaries use SDL's native D3D12/Metal GPU backend when
available. They have been compile-verified here but not run on those systems.
