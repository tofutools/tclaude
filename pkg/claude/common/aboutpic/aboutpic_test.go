package aboutpic

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var red, blue = color.NRGBA{220, 20, 20, 255}, color.NRGBA{20, 20, 220, 255}

func cut(data []byte) (Pictures, error) { return Cut(context.Background(), data) }

// halves is an image whose top half is red and whose bottom half is blue.
func halves(w, h int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, map[bool]color.Color{true: red, false: blue}[y < h/2])
		}
	}
	return img
}

func isLike(t *testing.T, want color.NRGBA, got color.Color) {
	t.Helper()
	c := color.NRGBAModel.Convert(got).(color.NRGBA)
	near := func(a, b uint8) bool { return max(a, b)-min(a, b) < 25 }
	assert.True(t, near(c.R, want.R) && near(c.B, want.B), "%v is not like %v", c, want)
}

func decoded(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	return img
}

func TestCutDrawsSquares(t *testing.T) {
	var in bytes.Buffer
	require.NoError(t, png.Encode(&in, halves(300, 100)))
	out, err := cut(in.Bytes())
	require.NoError(t, err)
	small, large := decoded(t, out.Small), decoded(t, out.Large)
	assert.Equal(t, image.Rect(0, 0, Small, Small), small.Bounds())
	assert.Equal(t, image.Rect(0, 0, Large, Large), large.Bounds())
	isLike(t, red, large.At(20, 20))
	isLike(t, blue, large.At(20, 236))
}

// withExif puts Exif data into a JPEG: how it was held, and a text that must not come out.
func withExif(t *testing.T, img image.Image, held uint16) []byte {
	t.Helper()
	var in bytes.Buffer
	require.NoError(t, jpeg.Encode(&in, img, &jpeg.Options{Quality: 95}))
	tiff := []byte("II*\x00\x08\x00\x00\x00\x01\x00")
	tiff = binary.LittleEndian.AppendUint16(tiff, 0x0112)
	tiff = binary.LittleEndian.AppendUint16(tiff, 3)
	tiff = binary.LittleEndian.AppendUint32(tiff, 1)
	tiff = binary.LittleEndian.AppendUint16(tiff, held)
	tiff = append(tiff, "\x00\x00\x00\x00\x00\x00taken-at-home"...)
	body := append([]byte("Exif\x00\x00"), tiff...)
	out := append([]byte{0xFF, 0xD8, 0xFF, 0xE1}, binary.BigEndian.AppendUint16(nil, uint16(len(body)+2))...)
	return append(append(out, body...), in.Bytes()[2:]...)
}

func TestCutTurnsAPhotoAndDropsItsData(t *testing.T) {
	for held, topIsAt := range map[uint16]image.Point{1: {128, 20}, 3: {128, 236}, 6: {236, 128}, 8: {20, 128}} {
		out, err := cut(withExif(t, halves(200, 200), held))
		require.NoError(t, err)
		isLike(t, red, decoded(t, out.Large).At(topIsAt.X, topIsAt.Y))
		assert.NotContains(t, string(out.Large)+string(out.Small), "taken-at-home")
		assert.NotContains(t, string(out.Large), "eXIf")
	}
}

func TestCutTakesWebP(t *testing.T) {
	one, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	require.NoError(t, err)
	out, err := cut(one)
	require.NoError(t, err)
	assert.Equal(t, Large, decoded(t, out.Large).Bounds().Dx())
}

func TestCutRefuses(t *testing.T) {
	var anim, fine bytes.Buffer
	require.NoError(t, gif.Encode(&anim, halves(10, 10), nil))
	require.NoError(t, png.Encode(&fine, halves(10, 10)))
	// A small file that says it is enormous.
	bomb := bytes.Clone(fine.Bytes())
	binary.BigEndian.PutUint32(bomb[16:], 60_000)
	binary.BigEndian.PutUint32(bomb[20:], 60_000)
	binary.BigEndian.PutUint32(bomb[29:], crc32.ChecksumIEEE(bomb[12:29]))
	for name, data := range map[string][]byte{
		"nothing": nil, "a gif": anim.Bytes(), "an svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		"half a png": fine.Bytes()[:40], "a huge one": bomb, "too many bytes": append(fine.Bytes(), make([]byte, MaxBytes)...),
	} {
		_, err := cut(data)
		assert.Error(t, err, name)
	}
	_, err := cut(bomb)
	assert.ErrorContains(t, err, "60000 × 60000")
}

// Each scan goes over the whole picture, and has hardly any bytes.
func TestCutRefusesAJPEGOfManyScans(t *testing.T) {
	whole, scans := withExif(t, halves(64, 64), 1), bytes.Repeat([]byte{0xFF, 0xDA, 0, 2}, 1000)
	_, err := cut(append(slices.Clone(whole), scans...))
	assert.NoError(t, err, "a phone has a film behind the picture")
	// One that hides what it is counts as progressive.
	hidden := append([]byte{0xFF, 0xD8, 0xFF, 0xD0}, whole[2:]...)
	_, err = cut(append(hidden, scans...))
	assert.ErrorContains(t, err, "too many parts")
}

func TestCutWaitsNoLongerThanItsCaller(t *testing.T) {
	one <- struct{}{}
	defer func() { <-one }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Cut(ctx, withExif(t, halves(8, 8), 1))
	assert.ErrorIs(t, err, context.Canceled)
}

func TestAgainTakesOnlyWhatCutMade(t *testing.T) {
	var large bytes.Buffer
	require.NoError(t, png.Encode(&large, halves(300, 300)))
	_, err := Again(t.Context(), large.Bytes())
	assert.Error(t, err)
	made, err := cut(large.Bytes())
	require.NoError(t, err)
	_, err = Again(t.Context(), made.Large)
	assert.NoError(t, err)
}

func TestOrientationOfDamagedData(t *testing.T) {
	whole := withExif(t, halves(8, 8), 6)
	for n := range min(len(whole), 80) {
		jpegHead(whole[:n])
	}
	held, progressive := jpegHead(whole)
	assert.Equal(t, 6, held)
	assert.False(t, progressive)
}
