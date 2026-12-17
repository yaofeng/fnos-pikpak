package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestBuildICNSChunks(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			src.Set(x, y, color.NRGBA{R: uint8(x * 20), G: uint8(y * 20), B: 128, A: 255})
		}
	}
	data, err := buildICNS(src)
	if err != nil {
		t.Fatalf("buildICNS: %v", err)
	}
	if string(data[:4]) != "icns" {
		t.Fatalf("magic = %q", data[:4])
	}
	if got := int(binary.BigEndian.Uint32(data[4:8])); got != len(data) {
		t.Fatalf("total length = %d, want %d", got, len(data))
	}
	off := 8
	idx := 0
	for off < len(data) {
		if idx >= len(icnsChunks) {
			t.Fatalf("too many chunks")
		}
		typ := string(data[off : off+4])
		size := int(binary.BigEndian.Uint32(data[off+4 : off+8]))
		if typ != icnsChunks[idx].typ {
			t.Fatalf("chunk %d type = %q, want %q", idx, typ, icnsChunks[idx].typ)
		}
		payload := data[off+8 : off+size]
		img, err := png.Decode(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("chunk %s: decode png: %v", typ, err)
		}
		if got := img.Bounds().Dx(); got != icnsChunks[idx].size {
			t.Fatalf("chunk %s width = %d, want %d", typ, got, icnsChunks[idx].size)
		}
		off += size
		idx++
	}
	if idx != len(icnsChunks) {
		t.Fatalf("parsed %d chunks, want %d", idx, len(icnsChunks))
	}
}