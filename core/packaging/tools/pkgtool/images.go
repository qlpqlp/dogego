package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"

	"golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	bgTop     = color.RGBA{0xff, 0xfb, 0xf0, 0xff}
	bgBottom  = color.RGBA{0xf6, 0xdc, 0x9c, 0xff}
	nameColor = color.RGBA{0x3b, 0x2a, 0x14, 0xff}
	verColor  = color.RGBA{0x6b, 0x52, 0x32, 0xff}
)

// Inno Setup 6 picks the closest size for the current DPI (100% to 200%).
var wizardScales = []float64{1, 1.25, 1.5, 1.75, 2}

var iconSizes = []int{16, 24, 32, 48, 64, 128, 256, 512, 1024}

var icoSizes = []int{16, 24, 32, 48, 64, 128, 256}

func runImages(args []string) error {
	fs := newFlags("images")
	out := fs.String("out", "", "output directory")
	logoPath := fs.String("logo", filepath.Join("ui", "static", "dogego_idle.png"), "DogeGo logo PNG")
	ver := fs.String("version", releaseVersion(), "version printed under the logo")
	_ = fs.Parse(args)
	if *out == "" {
		return fmt.Errorf("images: -out is required")
	}
	logo, err := loadPNG(*logoPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	for i, s := range wizardScales {
		w, h := scaled(164, s), scaled(314, s)
		big, err := wizardImage(logo, w, h, *ver)
		if err != nil {
			return err
		}
		if err := writeBMP(filepath.Join(*out, fmt.Sprintf("wizard-%d.bmp", 100+25*i)), big); err != nil {
			return err
		}
		if i == 0 {
			if err := writePNG(filepath.Join(*out, "wizard-preview.png"), big); err != nil {
				return err
			}
		}
		sz := scaled(55, s)
		if err := writeBMP(filepath.Join(*out, fmt.Sprintf("wizard-small-%d.bmp", 100+25*i)), smallImage(logo, sz)); err != nil {
			return err
		}
	}
	iconDir := filepath.Join(*out, "icons")
	if err := os.MkdirAll(iconDir, 0o755); err != nil {
		return err
	}
	for _, n := range iconSizes {
		if err := writePNG(filepath.Join(iconDir, fmt.Sprintf("dogego-%d.png", n)), squareIcon(logo, n)); err != nil {
			return err
		}
	}
	return writeICO(filepath.Join(*out, "dogego.ico"), logo)
}

func scaled(n int, s float64) int { return int(float64(n)*s + 0.5) }

func loadPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return img, nil
}

// fitInto scales src (keeping aspect) to fit a box and draws it centered at (cx, top).
func fitInto(dst draw.Image, src image.Image, box int, cx, top int) int {
	b := src.Bounds()
	w, h := box, box
	if b.Dx() > b.Dy() {
		h = box * b.Dy() / b.Dx()
	} else {
		w = box * b.Dx() / b.Dy()
	}
	r := image.Rect(cx-w/2, top, cx-w/2+w, top+h)
	draw.CatmullRom.Scale(dst, r, src, b, draw.Over, nil)
	return h
}

func gradient(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		t := float64(y) / float64(h-1)
		c := color.RGBA{
			R: lerp(bgTop.R, bgBottom.R, t),
			G: lerp(bgTop.G, bgBottom.G, t),
			B: lerp(bgTop.B, bgBottom.B, t),
			A: 0xff,
		}
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func lerp(a, b uint8, t float64) uint8 {
	return uint8(float64(a) + (float64(b)-float64(a))*t + 0.5)
}

func wizardImage(logo image.Image, w, h int, ver string) (*image.RGBA, error) {
	img := gradient(w, h)
	logoH := fitInto(img, logo, w*78/100, w/2, h*16/100)
	nameFace, err := face(gobold.TTF, float64(w)*0.165)
	if err != nil {
		return nil, err
	}
	verFace, err := face(goregular.TTF, float64(w)*0.078)
	if err != nil {
		return nil, err
	}
	y := h*16/100 + logoH + h*9/100
	drawCentered(img, nameFace, nameColor, "DogeGo", w/2, y)
	drawCentered(img, verFace, verColor, "Version "+ver, w/2, y+h*7/100)
	return img, nil
}

func smallImage(logo image.Image, n int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	pad := n / 14
	fitInto(img, logo, n-2*pad, n/2, pad)
	return img
}

func squareIcon(logo image.Image, n int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, n, n))
	fitInto(img, logo, n, n/2, 0)
	return img
}

func face(ttf []byte, size float64) (font.Face, error) {
	f, err := opentype.Parse(ttf)
	if err != nil {
		return nil, err
	}
	return opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
}

func drawCentered(dst draw.Image, f font.Face, c color.Color, s string, cx, baseline int) {
	d := &font.Drawer{Dst: dst, Src: image.NewUniform(c), Face: f}
	width := d.MeasureString(s).Round()
	d.Dot = fixed.P(cx-width/2, baseline)
	d.DrawString(s)
}

func writeBMP(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := bmp.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// writeICO writes a multi-size icon with PNG-compressed entries (Windows Vista and later).
func writeICO(path string, logo image.Image) error {
	var pngs [][]byte
	for _, n := range icoSizes {
		var b bytes.Buffer
		if err := png.Encode(&b, squareIcon(logo, n)); err != nil {
			return err
		}
		pngs = append(pngs, b.Bytes())
	}
	var out bytes.Buffer
	le := binary.LittleEndian
	_ = binary.Write(&out, le, [3]uint16{0, 1, uint16(len(icoSizes))})
	offset := 6 + 16*len(icoSizes)
	for i, n := range icoSizes {
		dim := uint8(n)
		if n >= 256 {
			dim = 0
		}
		_ = binary.Write(&out, le, struct {
			W, H, Colors, Reserved uint8
			Planes, BPP            uint16
			Size, Offset           uint32
		}{dim, dim, 0, 0, 1, 32, uint32(len(pngs[i])), uint32(offset)})
		offset += len(pngs[i])
	}
	for _, p := range pngs {
		out.Write(p)
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}
