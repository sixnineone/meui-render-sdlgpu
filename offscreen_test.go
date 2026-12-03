package sdlgpu

import "testing"

func TestOffscreenClear(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	t.Logf("driver=%s", d.Driver())
	if err := d.OffscreenClear(FColor{0.25, 0.5, 0.75, 1}); err != nil {
		t.Fatal(err)
	}
}
