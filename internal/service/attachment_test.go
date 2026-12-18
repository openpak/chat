package service

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"
)

func makeTestGIF(frames int) []byte {
	palette := color.Palette{color.Black, color.White}
	g := &gif.GIF{LoopCount: 0}
	for i := 0; i < frames; i++ {
		img := image.NewPaletted(image.Rect(0, 0, 4, 4), palette)
		g.Image = append(g.Image, img)
		g.Delay = append(g.Delay, 10)
	}
	var b bytes.Buffer
	_ = gif.EncodeAll(&b, g)
	return b.Bytes()
}

func TestCommunityAttachment(t *testing.T) {
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	animGIF := makeTestGIF(2)
	tooManyFramesGIF := makeTestGIF(maxGifFrames + 1)

	// Valid PNG slightly larger than 1 MiB (uncompressed-ish noisy RGBA) within 4 MiB.
	bigImg := image.NewNRGBA(image.Rect(0, 0, 900, 900))
	for y := 0; y < 900; y++ {
		for x := 0; x < 900; x++ {
			off := bigImg.PixOffset(x, y)
			bigImg.Pix[off] = uint8((x*73 + y*151) ^ (x * y))
			bigImg.Pix[off+1] = uint8((x*41 + y*97) ^ (x + y*3))
			bigImg.Pix[off+2] = uint8((x*19 + y*53) ^ (x*5 - y))
			bigImg.Pix[off+3] = 255
		}
	}
	var bigPNG bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&bigPNG, bigImg)
	if bigPNG.Len() <= maxTextAttachmentBytes || bigPNG.Len() > maxMediaAttachmentBytes {
		t.Fatalf("expected bigPNG between 1 MiB and 4 MiB, got %d", bigPNG.Len())
	}

	for _, x := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"screenshot.png", b.Bytes(), true},
		{"big.png", bigPNG.Bytes(), true},
		{"anim.gif", animGIF, true},
		{"readme.log", []byte("ok"), true},
		{"../x.txt", []byte("ok"), false},
		{"x.png", []byte("fake"), false},
		{"x.jpg", b.Bytes(), false},
		{"fake.gif", b.Bytes(), false},
		{"corrupt.gif", []byte("GIF89a-not-real"), false},
		{"many.gif", tooManyFramesGIF, false},
		{"x.txt", make([]byte, 1<<20+1), false},
		{"x.html", []byte("html"), false},
	} {
		c := Command{Action: "send", Filename: x.name, Attachment: x.data}
		if (c.validateAttachment() == nil) != x.ok {
			t.Errorf("%s: unexpected result (want ok=%v)", x.name, x.ok)
		}
		if x.name == "anim.gif" {
			decoded, err := gif.DecodeAll(bytes.NewReader(c.Attachment))
			if err != nil || len(decoded.Image) != 2 {
				t.Errorf("anim.gif: expected 2 frames after re-encode, got err=%v frames=%d", err, len(decoded.Image))
			}
		}
	}
}
