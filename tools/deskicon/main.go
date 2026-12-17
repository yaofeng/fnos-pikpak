// Command deskicon generates the desktop app icon assets from the official
// PikPak icon: desktop/build/appicon.png and the macOS .icns container with
// modern PNG chunks. Run `make desktop-icons` after replacing the source;
// the generated files are committed so the build does not depend on this tool.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
)

const (
	sourcePath = "assets/icon-source.png"
	buildDir   = "desktop/build"
)

type icnsChunk struct {
	typ  string
	size int
}

// icnsChunks covers the standard 16..512 pixel slots. Source art is 180x180,
// so larger slots are smooth upscales; Finder still picks the matching size.
var icnsChunks = []icnsChunk{
	{"icp4", 16},
	{"icp5", 32},
	{"ic12", 64},
	{"ic07", 128},
	{"ic13", 256},
	{"ic09", 512},
}

func main() {
	if err := run(sourcePath, buildDir); err != nil {
		log.Fatal(err)
	}
	fmt.Println("desktop/build/appicon.png")
	fmt.Println("desktop/build/darwin/icons.icns")
}

func run(source, outDir string) error {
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
	if err := os.WriteFile(filepath.Join(outDir, "appicon.png"), raw, 0o644); err != nil {
		return err
	}
	icns, err := buildICNS(src)
	if err != nil {
		return err
	}
	dir := filepath.Join(outDir, "darwin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "icons.icns"), icns, 0o644)
}

func buildICNS(src image.Image) ([]byte, error) {
	var body bytes.Buffer
	for _, chunk := range icnsChunks {
		img := render(src, chunk.size)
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

func render(src image.Image, size int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	return dst
}