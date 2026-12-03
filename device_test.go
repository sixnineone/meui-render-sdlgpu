package sdlgpu

import "testing"

func TestCreateDevice(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	t.Logf("driver=%s", d.Driver())
}

func TestClearWindow(t *testing.T) {
	d, err := New(false)
	if err != nil {
		t.Skipf("SDL GPU unavailable: %v", err)
	}
	defer d.Close()
	win := d.CreateWindow("sdlgpu-test", 320, 240)
	if win == nil {
		t.Skip("no window")
	}
	defer d.DestroyWindow(win)
	if err := d.Claim(win); err != nil {
		t.Skipf("claim: %v", err)
	}
	defer d.ReleaseWindow(win)
	if err := d.Clear(win, FColor{0.2, 0.3, 0.4, 1}); err != nil {
		t.Fatal(err)
	}
}
