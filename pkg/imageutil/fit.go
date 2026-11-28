package imageutil

import (
	"bytes"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/jpeg"

	"golang.org/x/image/draw"
)

// Cover photo size — the Facebook profile cover (820×312 on desktop), stored at 2× for sharp
// screens. Every guide cover is saved at exactly this size, whatever the guide uploads.
const (
	CoverWidth   = 1640
	CoverHeight  = 624
	CoverQuality = 82 // JPEG — a 1640×624 photo lands around 120–300 KB
)

// Fit centre-crops img to w:h, scales it to w×h (high-quality Catmull-Rom) and re-encodes it as a
// baseline JPEG. Smaller sources are scaled up so the stored file is always exactly w×h.
// Re-encoding also strips EXIF/GPS metadata. Transparent areas (PNG/WEBP) become white.
func Fit(img *Image, w, h, quality int) (*Image, error) {
	src, _, err := image.Decode(bytes.NewReader(img.Data))
	if err != nil {
		return nil, ErrInvalidImage.WithMessage("image is corrupted or unsupported")
	}

	// largest w:h window in the middle of the photo
	b := src.Bounds()
	cw, ch := b.Dx(), b.Dy()
	if cw*h > ch*w { // too wide → trim the sides
		cw = ch * w / h
	} else { // too tall → trim top and bottom
		ch = cw * h / w
	}
	x0 := b.Min.X + (b.Dx()-cw)/2
	y0 := b.Min.Y + (b.Dy()-ch)/2
	crop := image.Rect(x0, y0, x0+cw, y0+ch)

	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	stddraw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, stddraw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Over, nil)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return &Image{Data: buf.Bytes(), MIME: "image/jpeg", Ext: "jpg", Width: w, Height: h}, nil
}
