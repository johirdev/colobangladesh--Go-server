package imageutil

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func pngOf(t *testing.T, w, h int) *Image {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			m.Set(x, y, color.RGBA{uint8(x), uint8(y), 120, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, m); err != nil {
		t.Fatal(err)
	}
	return &Image{Data: buf.Bytes(), MIME: "image/png", Ext: "png", Width: w, Height: h}
}

func TestFitAlwaysCoverSize(t *testing.T) {
	for _, sz := range [][2]int{{4000, 3000}, {800, 2000}, {500, 400}, {1640, 624}, {3000, 500}} {
		out, err := Fit(pngOf(t, sz[0], sz[1]), CoverWidth, CoverHeight, CoverQuality)
		if err != nil {
			t.Fatalf("%v: %v", sz, err)
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(out.Data))
		if err != nil {
			t.Fatal(err)
		}
		if format != "jpeg" || cfg.Width != CoverWidth || cfg.Height != CoverHeight {
			t.Fatalf("%v → %s %dx%d", sz, format, cfg.Width, cfg.Height)
		}
	}
}

func TestFitRejectsGarbage(t *testing.T) {
	if _, err := Fit(&Image{Data: []byte("nope")}, CoverWidth, CoverHeight, CoverQuality); err == nil {
		t.Fatal("want error")
	}
}
