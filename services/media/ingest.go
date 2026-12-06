package media

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"

	"ruehrstaat-backend/errors"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	DisplayEdge = 2560
	ThumbEdge   = 640
)

// Content types accepted for upload, by sniffed type, with the file extension stored for the original.
var acceptedTypes = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/webp": "webp",
}

// image.DecodeConfig format names for the accepted content types.
var formatForType = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpeg",
	"image/webp": "webp",
}

// Decoding a large screenshot takes a few hundred MB, so only two uploads are processed at a time.
var processing = make(chan struct{}, 2)

// Background for transparent pixels in the JPEG sizes: the site's dark surface colour.
var flattenBackground = color.RGBA{R: 0x0b, G: 0x0d, B: 0x10, A: 0xff}

// Ingested is a checked upload with its generated sizes, ready to be saved.
type Ingested struct {
	ContentType string
	Ext         string
	Width       int
	Height      int
	Original    []byte
	Display     []byte
	Thumb       []byte
}

// Ingest reads and checks an upload by its content, never by its name or declared type,
// and renders the display and thumbnail sizes.
func Ingest(ctx context.Context, r io.Reader) (*Ingested, *errors.RstError) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, ErrInvalidImage
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrImageTooLarge
	}
	if len(data) == 0 {
		return nil, ErrMissingFile
	}

	contentType := http.DetectContentType(data)
	ext, ok := acceptedTypes[contentType]
	if !ok {
		return nil, ErrInvalidImage
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != formatForType[contentType] || config.Width <= 0 || config.Height <= 0 {
		return nil, ErrInvalidImage
	}
	if int64(config.Width)*int64(config.Height) > MaxPixels {
		return nil, ErrImageTooManyPixels
	}

	select {
	case processing <- struct{}{}:
		defer func() { <-processing }()
	case <-ctx.Done():
		return nil, ErrMediaStorage
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrInvalidImage
	}

	display := fit(img, DisplayEdge)
	displayBytes, err := encodeJPEG(display, 85)
	if err != nil {
		return nil, ErrMediaStorage
	}
	thumbBytes, err := encodeJPEG(fit(display, ThumbEdge), 80)
	if err != nil {
		return nil, ErrMediaStorage
	}

	return &Ingested{
		ContentType: contentType,
		Ext:         ext,
		Width:       config.Width,
		Height:      config.Height,
		Original:    data,
		Display:     displayBytes,
		Thumb:       thumbBytes,
	}, nil
}

// fit scales src down so its longer edge is at most maxEdge (never up), onto an opaque background.
func fit(src image.Image, maxEdge int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > maxEdge || h > maxEdge {
		if w >= h {
			h = max(1, h*maxEdge/w)
			w = maxEdge
		} else {
			w = max(1, w*maxEdge/h)
			h = maxEdge
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: flattenBackground}, image.Point{}, draw.Src)
	if w == b.Dx() && h == b.Dy() {
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
	} else {
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	}
	return dst
}

func encodeJPEG(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
