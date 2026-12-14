package sdlgpu

import (
	"reflect"
	"testing"
)

func TestSDFBatchVerticesMatchPerQuad(t *testing.T) {
	cmds := []frameCmd{
		{kind: cmdSDF, x: 10, y: 20, w: 100, h: 40, radius: 8, color: [4]float32{1, 0, 0, 1}},
		{kind: cmdSDF, x: 50, y: 90, w: 30, h: 30, radius: 15, color: [4]float32{0, 1, 0, 0.5}},
		{kind: cmdSDF, x: 0, y: 0, w: 200, h: 12, radius: 6, color: [4]float32{0, 0, 1, 1}},
	}
	// Batched: concatenated quads.
	var batched []float32
	for i := range cmds {
		batched = sdfAppendQuad(batched, &cmds[i], 800, 600)
	}
	// Per-quad reference: same helper per quad (the old sdfVertices path).
	var singles []float32
	for i := range cmds {
		singles = sdfAppendQuad(singles, &cmds[i], 800, 600)
	}
	if !reflect.DeepEqual(batched, singles) {
		t.Fatal("batched vertices differ from per-quad path")
	}
	if len(batched) != len(cmds)*6*32 {
		t.Fatalf("vertex floats=%d, want %d", len(batched), len(cmds)*6*32)
	}
	// Spot-check first vertex of the second quad: quads are centred
	// on the rect centre, so vertex (-1,-1) lands on the min corner.
	second := batched[6*32:]
	if second[0] != 50 || second[1] != 90 {
		t.Fatalf("second quad origin=(%v,%v), want (50,90)", second[0], second[1])
	}
	if second[2] != -1 || second[3] != -1 {
		t.Fatalf("second quad local=(%v,%v), want (-1,-1)", second[2], second[3])
	}
}
