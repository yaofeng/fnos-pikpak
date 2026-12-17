// Command deskicon generates the desktop app icon assets from the official
// PikPak icon following the macOS app icon template:
//   - 1024x1024 canvas
//   - 824x824 icon shape centered with a transparent 100px outer margin
//   - continuous rounded corners (superellipse) instead of square corners
//   - original artwork and colours preserved inside the shape
//
// It writes desktop/build/appicon.png (1024x1024 master) and the multi-size
// desktop/build/darwin/icons.icns. Run `make desktop-icons` after replacing
// the source; the generated files are committed so the build does not depend
// on this tool.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/png"
	"log"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
)

const (
	sourcePath = "assets/icon-source.png"
	buildDir   = "desktop/build"

	// macOS app icon template: 1024 canvas with an 824x824 shape. The shape
	// uses Apple's continuous-corner squircle proportions, approximated by a
	// superellipse with exponent 5.
	canvasSize  = 1024
	shapeSize   = 824
	cornerPower = 5

	maskSamplesSmall = 8 // supersamples per axis for sizes <= 128
	maskSamplesWide  = 4 // supersamples per axis for larger sizes
)

type icnsChunk struct {
	typ  string
	size int
}

// icnsChunks covers the standard 16..1024 pixel slots. The source art is
// 180x180, so larger slots are smooth upscales; Finder still picks the
// matching size.
var icnsChunks = []icnsChunk{
	{"icp4", 16},
	{"icp5", 32},
	{"ic12", 64},
	{"ic07", 128},
	{"ic13", 256},
	{"ic09", 512},
	{"ic10", 1024},
}

func main() {
	previewDir := flag.String("preview-dir", "", "optional directory for light/dark background previews")
	flag.Parse()
	if err := run(sourcePath, buildDir, *previewDir); err != nil {
		log.Fatal(err)
	}
	fmt.Println("desktop/build/appicon.png")
	fmt.Println("desktop/build/darwin/icons.icns")
}

func run(source, outDir, previewDir string) error {
	raw, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	b := src.Bounds()
	if b.Dx() != b.Dy() {
		return fmt.Errorf("%s is %dx%d, want square", source, b.Dx(), b.Dy())
	}
	master := buildMaster(src)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if err := writePNG(filepath.Join(outDir, "appicon.png"), master); err != nil {
		return err
	}
	icns, err := buildICNS(master)
	if err != nil {
		return err
	}
	dir := filepath.Join(outDir, "darwin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "icons.icns"), icns, 0o644); err != nil {
		return err
	}
	if previewDir != "" {
		if err := writePreviews(master, previewDir); err != nil {
			return err
		}
	}
	return nil
}

// buildMaster renders the 1024x1024 macOS icon: the original artwork fills the
// central 824x824 shape box, then the template mask makes the outer margin and
// rounded corners transparent.
func buildMaster(src image.Image) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, canvasSize, canvasSize))
	margin := (canvasSize - shapeSize) / 2
	box := image.Rect(margin, margin, margin+shapeSize, margin+shapeSize)
	xdraw.CatmullRom.Scale(dst, box, src, src.Bounds(), xdraw.Src, nil)
	applyTemplateMask(dst)
	return dst
}

// applyTemplateMask multiplies pixel alpha by the superellipse coverage of the
// macOS template shape and clears RGB outside the shape, so all four corners
// are fully transparent at every size.
func applyTemplateMask(img *image.NRGBA) {
	b := img.Bounds()
	size := b.Dx()
	if b.Dy() != size || size == 0 {
		return
	}
	side := float64(size) * shapeSize / canvasSize
	half := side / 2
	samples := maskSamplesWide
	if size <= 128 {
		samples = maskSamplesSmall
	}
	total := float64(samples * samples)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			inside := 0
			for sy := 0; sy < samples; sy++ {
				py := (float64(y) + (float64(sy)+0.5)/float64(samples) - float64(size)/2) / half
				if py < -1 || py > 1 {
					continue
				}
				ay := superellipseTerm(py)
				for sx := 0; sx < samples; sx++ {
					px := (float64(x) + (float64(sx)+0.5)/float64(samples) - float64(size)/2) / half
					if px < -1 || px > 1 {
						continue
					}
					if ay+superellipseTerm(px) <= 1 {
						inside++
					}
				}
			}
			if inside == 0 {
				img.SetNRGBA(b.Min.X+x, b.Min.Y+y, color.NRGBA{})
				continue
			}
			c := img.NRGBAAt(b.Min.X+x, b.Min.Y+y)
			c.A = uint8(float64(c.A)*float64(inside)/total + 0.5)
			if c.A == 0 {
				c = color.NRGBA{}
			}
			img.SetNRGBA(b.Min.X+x, b.Min.Y+y, c)
		}
	}
}

// superellipseTerm returns |v|^5 for the continuous rounded-corner shape.
func superellipseTerm(v float64) float64 {
	if v < 0 {
		v = -v
	}
	v2 := v * v
	v4 := v2 * v2
	term := v4 * v
	for i := 5; i < cornerPower; i++ {
		term *= v
	}
	return term
}

// renderIcon renders one size from the masked master, re-applying the template
// mask so downsampling can never leak opaque pixels into the corners.
func renderIcon(master *image.NRGBA, size int) *image.NRGBA {
	if size == canvasSize {
		out := image.NewNRGBA(image.Rect(0, 0, size, size))
		copy(out.Pix, master.Pix)
		return out
	}
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), master, master.Bounds(), xdraw.Src, nil)
	applyTemplateMask(dst)
	return dst
}

func buildICNS(master *image.NRGBA) ([]byte, error) {
	var body bytes.Buffer
	for _, chunk := range icnsChunks {
		img := renderIcon(master, chunk.size)
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, img); err != nil {
			return nil, err
		}
		if len(chunk.typ) != 4 {
			return nil, errors.New("icns: chunk type must be 4 bytes")
		}
		var hdr [8]byte
		copy(hdr[:4], chunk.typ)
		binary.BigEndian.PutUint32(hdr[4:], uint32(8+pngBuf.Len()))
		body.Write(hdr[:])
		body.Write(pngBuf.Bytes())
	}
	out := bytes.NewBufferString("icns")
	var total [4]byte
	binary.BigEndian.PutUint32(total[:], uint32(8+body.Len()))
	out.Write(total[:])
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

const (
	previewWidth  = 1280
	previewHeight = 640
	previewBottom = 560
	previewGap    = 24
)

// writePreviews writes the icon over light and dark backgrounds at 512, 256,
// 128, 64, 32 and 16 pixels so the transparent rounded corners and margins are
// visible at every size.
func writePreviews(master *image.NRGBA, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	previews := []struct {
		name string
		bg   color.NRGBA
	}{
		{"icon-preview-light.png", color.NRGBA{R: 0xF5, G: 0xF5, B: 0xF7, A: 0xFF}},
		{"icon-preview-dark.png", color.NRGBA{R: 0x1C, G: 0x1C, B: 0x1E, A: 0xFF}},
	}
	for _, p := range previews {
		if err := writePNG(filepath.Join(dir, p.name), buildPreview(master, p.bg)); err != nil {
			return err
		}
	}
	return nil
}

func buildPreview(master *image.NRGBA, bg color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, previewWidth, previewHeight))
	stddraw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, stddraw.Src)
	sizes := []int{512, 256, 128, 64, 32, 16}
	total := previewGap * (len(sizes) - 1)
	for _, s := range sizes {
		total += s
	}
	x := (previewWidth - total) / 2
	for _, s := range sizes {
		icon := renderIcon(master, s)
		y := previewBottom - s
		xdraw.Over.Draw(img, image.Rect(x, y, x+s, y+s), icon, image.Point{})
		x += s + previewGap
	}
	return img
}