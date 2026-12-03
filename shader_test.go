package sdlgpu

import (
	"testing"

	"github.com/sixnineone/meui-shaders"
)

func TestCreateShader(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	if d.Driver() != "vulkan" {
		t.Skipf("SPIR-V test needs Vulkan, driver=%s", d.Driver())
	}
	for _, tc := range []struct {
		name  string
		stage int
	}{
		{"tri.vert.spv", shaderStageVertex},
		{"tri.frag.spv", shaderStageFragment},
	} {
		code, err := shaders.Read("spirv", tc.name)
		if err != nil {
			t.Fatal(err)
		}
		s, err := d.CreateShader(tc.stage, shaderFormatSPIRVValue, "vs_main", code, 1)
		if tc.stage == shaderStageFragment { // fragment entry is fs_main
			s, err = d.CreateShader(tc.stage, shaderFormatSPIRVValue, "fs_main", code, 1)
		}
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		d.ReleaseShader(s)
	}
}
