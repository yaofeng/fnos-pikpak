package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func testSource() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	blue := color.NRGBA{R: 0x30, G: 0x6e, B: 0xff, A: 0xff}
	white := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			c := blue
			if x >= 22 && x < 42 && y >= 26 && y < 42 {
				c = white
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

type parsedChunk struct {
	typ     string
	img     image.Image
	payload []byte
	raw     bool
}

func argbSide(typ string) int {
	switch typ {
	case "ic04":
		return 16
	case "ic05":
		return 32
	}
	return 0
}

func parseICNS(t *testing.T, data []byte) []parsedChunk {
	t.Helper()
	if len(data) < 8 || string(data[:4]) != "icns" {
		t.Fatalf("bad icns magic: %q", data[:min(8, len(data))])
	}
	if got := int(binary.BigEndian.Uint32(data[4:8])); got != len(data) {
		t.Fatalf("icns total length=%d, file=%d", got, len(data))
	}
	var out []parsedChunk
	for off := 8; off < len(data); {
		if off+8 > len(data) {
			t.Fatal("truncated icns chunk header")
		}
		typ := string(data[off : off+4])
		size := int(binary.BigEndian.Uint32(data[off+4 : off+8]))
		if size < 8 || off+size > len(data) {
			t.Fatalf("bad chunk %s size=%d", typ, size)
		}
		payload := data[off+8 : off+size]
		if side := argbSide(typ); side != 0 {
			img, err := decodeARGBPayload(payload, side)
			if err != nil {
				t.Fatalf("chunk %s: %v", typ, err)
			}
			out = append(out, parsedChunk{typ: typ, img: img, payload: payload, raw: true})
		} else {
			img, err := png.Decode(bytes.NewReader(payload))
			if err != nil {
				t.Fatalf("chunk %s: %v", typ, err)
			}
			out = append(out, parsedChunk{typ: typ, img: img, payload: payload})
		}
		off += size
	}
	return out
}

// decodeARGBPayload decodes the ic04/ic05 payload: "ARGB" + four per-channel
// PackBits-style RLE planes (alpha, red, green, blue).
func decodeARGBPayload(payload []byte, side int) (*image.NRGBA, error) {
	if len(payload) < 4 || string(payload[:4]) != "ARGB" {
		return nil, errors.New("missing ARGB header")
	}
	n := side * side
	pos := 4
	planes := make([][]byte, 4)
	for i := range planes {
		plane := make([]byte, n)
		if err := rleDecodeChannel(payload, &pos, plane); err != nil {
			return nil, err
		}
		planes[i] = plane
	}
	if pos != len(payload) {
		return nil, errors.New("trailing bytes after ARGB planes")
	}
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	for k := 0; k < n; k++ {
		x, y := k%side, k/side
		img.SetNRGBA(x, y, color.NRGBA{
			A: planes[0][k],
			R: planes[1][k],
			G: planes[2][k],
			B: planes[3][k],
		})
	}
	return img, nil
}

func rleDecodeChannel(data []byte, pos *int, out []byte) error {
	for i := 0; i < len(out); {
		if *pos >= len(data) {
			return errors.New("truncated ARGB RLE channel")
		}
		ctrl := int(data[*pos])
		*pos++
		if ctrl < 0x80 {
			n := ctrl + 1
			if *pos+n > len(data) || i+n > len(out) {
				return errors.New("ARGB literal run out of bounds")
			}
			copy(out[i:i+n], data[*pos:*pos+n])
			*pos += n
			i += n
			continue
		}
		n := ctrl - 125
		if n < 3 || *pos >= len(data) || i+n > len(out) {
			return errors.New("ARGB repeat run out of bounds")
		}
		b := data[*pos]
		*pos++
		for k := 0; k < n; k++ {
			out[i+k] = b
		}
		i += n
	}
	return nil
}

func comparePixels(t *testing.T, label string, got, want image.Image) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("%s: bounds=%v want %v", label, got.Bounds(), want.Bounds())
	}
	b := got.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			gr, gg, gb, ga := got.At(x, y).RGBA()
			wr, wg, wb, wa := want.At(x, y).RGBA()
			if gr != wr || gg != wg || gb != wb || ga != wa {
				t.Fatalf("%s: pixel (%d,%d) got %d,%d,%d,%d want %d,%d,%d,%d",
					label, x, y, gr>>8, gg>>8, gb>>8, ga>>8, wr>>8, wg>>8, wb>>8, wa>>8)
			}
		}
	}
}

func alphaAt(img image.Image, x, y int) uint8 {
	_, _, _, a := img.At(x, y).RGBA()
	return uint8(a >> 8)
}

func rgbAt(img image.Image, x, y int) (uint8, uint8, uint8) {
	r, g, b, _ := img.At(x, y).RGBA()
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
}

func alphaBounds(img image.Image) (minX, minY, maxX, maxY int) {
	b := img.Bounds()
	minX, minY = b.Dx(), b.Dy()
	maxX, maxY = -1, -1
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			if alphaAt(img, x, y) == 0 {
				continue
			}
			if x < minX {
				minX = x
			}
			if y < minY {
				minY = y
			}
			if x > maxX {
				maxX = x
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	return
}

func assertRoundedTransparentEdges(t *testing.T, label string, img image.Image) {
	t.Helper()
	b := img.Bounds()
	s := b.Dx()
	if b.Dy() != s {
		t.Fatalf("%s: not square %dx%d", label, b.Dx(), b.Dy())
	}
	// The template's 100/1024 outer margin is at least one pixel at 16px, so
	// the whole border ring and all four 2x2 corner blocks must be transparent:
	// a square bottom edge or opaque corner would fail here.
	for i := 0; i < s; i++ {
		for _, p := range [][2]int{{i, 0}, {i, s - 1}, {0, i}, {s - 1, i}} {
			if a := alphaAt(img, p[0], p[1]); a != 0 {
				t.Fatalf("%s: border pixel (%d,%d) alpha=%d, want 0", label, p[0], p[1], a)
			}
		}
	}
	for _, p := range [][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}, {s - 1, 0}, {s - 2, 0}, {s - 1, 1}, {s - 2, 1}, {0, s - 1}, {1, s - 1}, {0, s - 2}, {1, s - 2}, {s - 1, s - 1}, {s - 2, s - 1}, {s - 1, s - 2}, {s - 2, s - 2}} {
		if a := alphaAt(img, p[0], p[1]); a != 0 {
			t.Fatalf("%s: corner pixel (%d,%d) alpha=%d, want 0", label, p[0], p[1], a)
		}
	}
	if a := alphaAt(img, s/2, s/2); a == 0 {
		t.Fatalf("%s: center is transparent", label)
	}
	opaque := 0
	for y := 0; y < s; y++ {
		for x := 0; x < s; x++ {
			if alphaAt(img, x, y) >= 128 {
				opaque++
			}
		}
	}
	ratio := float64(opaque) / float64(s*s)
	if ratio < 0.45 || ratio > 0.72 {
		t.Fatalf("%s: opaque ratio %.3f outside expected macOS icon template range", label, ratio)
	}
}

func TestTemplateGeometryAndColors(t *testing.T) {
	master := buildMaster(testSource())
	if got := master.Bounds().Dx(); got != 1024 || master.Bounds().Dy() != 1024 {
		t.Fatalf("master size=%dx%d", master.Bounds().Dx(), master.Bounds().Dy())
	}
	assertRoundedTransparentEdges(t, "master", master)

	// 100px transparent margin around the 824x824 shape on the 1024 canvas.
	minX, minY, maxX, maxY := alphaBounds(master)
	if minX != 100 || minY != 100 || maxX != 923 || maxY != 923 {
		t.Fatalf("opaque bounds=(%d,%d)-(%d,%d), want (100,100)-(923,923)", minX, minY, maxX, maxY)
	}
	for x := 0; x < 100; x++ {
		if alphaAt(master, x, 512) != 0 || alphaAt(master, 512, x) != 0 {
			t.Fatalf("margin pixel at %d is not transparent", x)
		}
	}
	for x := 924; x < 1024; x++ {
		if alphaAt(master, x, 512) != 0 || alphaAt(master, 512, x) != 0 {
			t.Fatalf("right/bottom margin pixel at %d is not transparent", x)
		}
	}
	// Continuous corner: points inside the bounding box but outside the
	// squircle are transparent; points well inside it are opaque.
	if a := alphaAt(master, 140, 140); a != 0 {
		t.Fatalf("corner region (140,140) alpha=%d, want 0", a)
	}
	if a := alphaAt(master, 220, 220); a != 255 {
		t.Fatalf("inner corner region (220,220) alpha=%d, want 255", a)
	}

	// Original artwork and colours are preserved: solid blue background and
	// the white centre artwork from the source.
	if r, g, b := rgbAt(master, 300, 512); r != 0x30 || g != 0x6e || b != 0xff {
		t.Fatalf("background colour=%x,%x,%x, want 306eff", r, g, b)
	}
	if r, g, b := rgbAt(master, 512, 512); r != 0xff || g != 0xff || b != 0xff {
		t.Fatalf("artwork colour=%x,%x,%x, want ffffff", r, g, b)
	}
}

func TestICNSAllSizesHaveTransparentRoundedCorners(t *testing.T) {
	master := buildMaster(testSource())
	data, err := buildICNS(master)
	if err != nil {
		t.Fatalf("buildICNS: %v", err)
	}
	chunks := parseICNS(t, data)
	if len(chunks) != len(icnsChunks) {
		t.Fatalf("chunks=%d, want %d", len(chunks), len(icnsChunks))
	}
	for i, chunk := range chunks {
		want := icnsChunks[i]
		if chunk.typ != want.typ || chunk.img.Bounds().Dx() != want.size {
			t.Fatalf("chunk %d: got %s/%d, want %s/%d", i, chunk.typ, chunk.img.Bounds().Dx(), want.typ, want.size)
		}
		if chunk.raw != want.argb {
			t.Fatalf("chunk %s: raw=%v, want %v", want.typ, chunk.raw, want.argb)
		}
		if want.argb {
			if !bytes.HasPrefix(chunk.payload, []byte("ARGB")) {
				t.Fatalf("chunk %s: payload does not start with ARGB", want.typ)
			}
			if bytes.HasPrefix(chunk.payload, []byte("\x89PNG")) {
				t.Fatalf("chunk %s: legacy ic04/ic05 must not contain PNG data", want.typ)
			}
			comparePixels(t, "decoded "+want.typ, chunk.img, renderIcon(master, want.size))
		} else if !bytes.HasPrefix(chunk.payload, []byte("\x89PNG")) {
			t.Fatalf("chunk %s: expected PNG payload", want.typ)
		}
		assertRoundedTransparentEdges(t, "icns "+want.typ, chunk.img)
		// The bottom row and bottom corners are the regression guard for a
		// square bottom edge at small sizes.
		if want.size <= 64 {
			s := want.size
			for x := 0; x < s; x++ {
				if a := alphaAt(chunk.img, x, s-1); a != 0 {
					t.Fatalf("%s bottom edge pixel (%d,%d) alpha=%d", want.typ, x, s-1, a)
				}
			}
			if alphaAt(chunk.img, s-2, s-2) != 0 {
				t.Fatalf("%s bottom-right corner is opaque", want.typ)
			}
		}
	}
}

func TestRunWritesAssetsAndPreviews(t *testing.T) {
	out := t.TempDir()
	previews := t.TempDir()
	if err := run(filepath.Join("..", "..", "assets", "icon-source.png"), out, previews); err != nil {
		t.Fatalf("run: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(out, "appicon.png"))
	if err != nil {
		t.Fatal(err)
	}
	appIcon, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if appIcon.Bounds().Dx() != 1024 || appIcon.Bounds().Dy() != 1024 {
		t.Fatalf("appicon size=%dx%d", appIcon.Bounds().Dx(), appIcon.Bounds().Dy())
	}
	assertRoundedTransparentEdges(t, "appicon", appIcon)

	icnsRaw, err := os.ReadFile(filepath.Join(out, "darwin", "icons.icns"))
	if err != nil {
		t.Fatal(err)
	}
	for _, chunk := range parseICNS(t, icnsRaw) {
		assertRoundedTransparentEdges(t, "generated "+chunk.typ, chunk.img)
	}

	light, err := readPNG(filepath.Join(previews, "icon-preview-light.png"))
	if err != nil {
		t.Fatal(err)
	}
	dark, err := readPNG(filepath.Join(previews, "icon-preview-dark.png"))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, b := rgbAt(light, 0, 0); r != 0xF5 || g != 0xF5 || b != 0xF7 {
		t.Fatalf("light preview background=%x,%x,%x", r, g, b)
	}
	if r, g, b := rgbAt(dark, 0, 0); r != 0x1C || g != 0x1C || b != 0x1E {
		t.Fatalf("dark preview background=%x,%x,%x", r, g, b)
	}
}

func readPNG(path string) (image.Image, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(raw))
}

// The committed assets consumed by the desktop build must be generated from
// the current source and tool, and every ICNS size must have transparent
// rounded corners.
func TestCommittedDesktopAssetsAreCurrent(t *testing.T) {
	rawSrc, err := os.ReadFile(filepath.Join("..", "..", "assets", "icon-source.png"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := png.Decode(bytes.NewReader(rawSrc))
	if err != nil {
		t.Fatal(err)
	}
	master := buildMaster(src)

	wantICNS, err := buildICNS(master)
	if err != nil {
		t.Fatal(err)
	}
	gotICNS, err := os.ReadFile(filepath.Join("..", "..", "desktop", "build", "darwin", "icons.icns"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotICNS, wantICNS) {
		t.Fatal("desktop/build/darwin/icons.icns is stale; run `make desktop-icons`")
	}
	for _, chunk := range parseICNS(t, gotICNS) {
		assertRoundedTransparentEdges(t, "committed "+chunk.typ, chunk.img)
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, master); err != nil {
		t.Fatal(err)
	}
	gotAppIcon, err := os.ReadFile(filepath.Join("..", "..", "desktop", "build", "appicon.png"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotAppIcon, pngBuf.Bytes()) {
		t.Fatal("desktop/build/appicon.png is stale; run `make desktop-icons`")
	}
}
func assertIconColors(t *testing.T, label string, img image.Image) {
	t.Helper()
	b := img.Bounds()
	blue, white, other := 0, 0, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a>>8 < 128 {
				continue
			}
			r8, g8, b8 := int(r>>8), int(g>>8), int(bl>>8)
			switch {
			case absInt(r8-0x30) <= 70 && absInt(g8-0x6e) <= 70 && absInt(b8-0xff) <= 70:
				blue++
			case r8 > 200 && g8 > 200 && b8 > 200:
				white++
			default:
				other++
			}
		}
	}
	total := blue + white + other
	if total == 0 || other > total/3 {
		t.Fatalf("%s: decoded pixels look like noise (blue=%d white=%d other=%d)", label, blue, white, other)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// macOS decodes ic04/ic05 through AppKit/iconutil; the old PNG payloads in
// icp4/icp5 rendered as opaque colour noise at 16/32px. Run the native decoder
// on macOS and verify the small icons decode to the expected rounded artwork.
func TestMacOSNativeICNSDecode(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("iconutil native ICNS decoding requires macOS")
	}
	iconutil, err := exec.LookPath("iconutil")
	if err != nil {
		t.Skip("iconutil not found")
	}
	rawSrc, err := os.ReadFile(filepath.Join("..", "..", "assets", "icon-source.png"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := png.Decode(bytes.NewReader(rawSrc))
	if err != nil {
		t.Fatal(err)
	}
	icnsData, err := buildICNS(buildMaster(src))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	icnsPath := filepath.Join(dir, "icons.icns")
	if err := os.WriteFile(icnsPath, icnsData, 0o644); err != nil {
		t.Fatal(err)
	}
	iconset := filepath.Join(dir, "test.iconset")
	out, err := exec.Command(iconutil, "-c", "iconset", "-o", iconset, icnsPath).CombinedOutput()
	if err != nil {
		entries, _ := os.ReadDir(dir)
		t.Fatalf("iconutil failed: %v\n%s\nfiles=%v", err, out, entries)
	}
	for _, tc := range []struct {
		name string
		size int
	}{
		{"icon_16x16.png", 16},
		{"icon_32x32.png", 32},
	} {
		img, err := readPNG(filepath.Join(iconset, tc.name))
		if err != nil {
			entries, _ := os.ReadDir(iconset)
			t.Fatalf("decode %s: %v (iconset files=%v)", tc.name, err, entries)
		}
		if img.Bounds().Dx() != tc.size || img.Bounds().Dy() != tc.size {
			t.Fatalf("%s: size=%v", tc.name, img.Bounds())
		}
		assertRoundedTransparentEdges(t, "iconutil "+tc.name, img)
		assertIconColors(t, "iconutil "+tc.name, img)
	}
}
