// Package aboutpic makes the pictures of agents and the operator from an uploaded image:
// squares of fixed sizes, drawn anew. Nothing of the upload is kept, so that neither what it
// says beside the picture (where it was taken) nor what is hidden in it is ever served.
package aboutpic

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"sync"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	// MaxBytes is the largest upload.
	MaxBytes = 10 << 20
	// maxPixels and maxSide bound what decoding takes, whatever the file's size says.
	maxPixels = 25_000_000
	maxSide   = 12_000

	// Small is drawn beside a post, Large on a card. Both are twice what the page shows.
	Small = 96
	Large = 256

	// ContentType is that of every picture.
	ContentType = "image/png"
)

// Pictures is an image at both sizes, as PNG.
type Pictures struct{ Small, Large []byte }

// ErrFormat: it is none of the kinds of image that are taken.
var ErrFormat = errors.New("the picture must be a PNG, JPEG or WebP image")

// one keeps it to one image at a time: a large one takes 200 MB while it is decoded.
var one sync.Mutex

// Cut decodes an image and draws the square in its middle at both sizes.
func Cut(data []byte) (Pictures, error) {
	if len(data) > MaxBytes {
		return Pictures{}, fmt.Errorf("the picture is larger than %d MB", MaxBytes>>20)
	}
	// By what the file is, never by what it is called. The image package's own registry
	// would also take what other packages registered there.
	var config func(r *bytes.Reader) (image.Config, error)
	var decode func(r *bytes.Reader) (image.Image, error)
	turn := 1
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		config = func(r *bytes.Reader) (image.Config, error) { return png.DecodeConfig(r) }
		decode = func(r *bytes.Reader) (image.Image, error) { return png.Decode(r) }
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		config = func(r *bytes.Reader) (image.Config, error) { return jpeg.DecodeConfig(r) }
		decode = func(r *bytes.Reader) (image.Image, error) { return jpeg.Decode(r) }
		turn = orientation(data)
	case len(data) > 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		config = func(r *bytes.Reader) (image.Config, error) { return webp.DecodeConfig(r) }
		decode = func(r *bytes.Reader) (image.Image, error) { return webp.Decode(r) }
	default:
		return Pictures{}, ErrFormat
	}
	c, err := config(bytes.NewReader(data))
	if err != nil {
		return Pictures{}, fmt.Errorf("the picture cannot be read: %w", err)
	}
	if c.Width < 1 || c.Height < 1 || c.Width > maxSide || c.Height > maxSide || c.Width*c.Height > maxPixels {
		return Pictures{}, fmt.Errorf("the picture is %d × %d; the most is %d megapixels, and %d on a side", c.Width, c.Height, maxPixels/1_000_000, maxSide)
	}
	one.Lock()
	defer one.Unlock()
	img, err := decode(bytes.NewReader(data))
	if err != nil {
		return Pictures{}, fmt.Errorf("the picture cannot be read: %w", err)
	}
	b := img.Bounds()
	side := min(b.Dx(), b.Dy())
	from := image.Rect(0, 0, side, side).Add(b.Min).Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
	large := image.NewNRGBA(image.Rect(0, 0, Large, Large))
	draw.CatmullRom.Scale(large, large.Bounds(), img, from, draw.Src, nil)
	large = turned(large, turn)
	small := image.NewNRGBA(image.Rect(0, 0, Small, Small))
	draw.CatmullRom.Scale(small, small.Bounds(), large, large.Bounds(), draw.Src, nil)
	var out Pictures
	if out.Small, err = encode(small); err != nil {
		return Pictures{}, err
	}
	out.Large, err = encode(large)
	return out, err
}

func encode(img image.Image) ([]byte, error) {
	var out bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, img)
	return out.Bytes(), err
}

// turned puts a square upright that a camera stored as orientation o (1 to 8) says.
func turned(in *image.NRGBA, o int) *image.NRGBA {
	if o <= 1 || o > 8 {
		return in
	}
	n := in.Bounds().Dx()
	out := image.NewNRGBA(in.Bounds())
	for y := range n {
		for x := range n {
			fx, fy := x, y
			switch o {
			case 2:
				fx = n - 1 - x
			case 3:
				fx, fy = n-1-x, n-1-y
			case 4:
				fy = n - 1 - y
			case 5:
				fx, fy = y, x
			case 6:
				fx, fy = y, n-1-x
			case 7:
				fx, fy = n-1-y, n-1-x
			case 8:
				fx, fy = n-1-y, x
			}
			out.SetNRGBA(x, y, in.At(fx, fy).(color.NRGBA))
		}
	}
	return out
}

// orientation reads from a JPEG's Exif data how the camera was held, 1 when it says nothing.
func orientation(data []byte) int {
	for at := 2; at+4 <= len(data) && data[at] == 0xFF; {
		kind, size := data[at+1], int(binary.BigEndian.Uint16(data[at+2:]))
		if kind == 0xDA || size < 2 || at+2+size > len(data) {
			break
		}
		if body := data[at+4 : at+2+size]; kind == 0xE1 && bytes.HasPrefix(body, []byte("Exif\x00\x00")) {
			return tiffOrientation(body[6:])
		}
		at += 2 + size
	}
	return 1
}

func tiffOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if string(tiff[:2]) == "II" {
		order = binary.LittleEndian
	}
	at := int64(order.Uint32(tiff[4:]))
	if at+2 > int64(len(tiff)) {
		return 1
	}
	entries := int64(order.Uint16(tiff[at:]))
	for i := range entries {
		e := at + 2 + 12*i
		if e+12 > int64(len(tiff)) {
			break
		}
		if order.Uint16(tiff[e:]) == 0x0112 {
			return int(order.Uint16(tiff[e+8:]))
		}
	}
	return 1
}
