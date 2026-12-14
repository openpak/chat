package service

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestCommunityAttachment(t *testing.T) {
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	for _, x := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"screenshot.png", b.Bytes(), true}, {"readme.log", []byte("ok"), true}, {"../x.txt", []byte("ok"), false}, {"x.png", []byte("fake"), false}, {"x.jpg", b.Bytes(), false}, {"x.txt", make([]byte, 1<<20+1), false}, {"x.html", []byte("html"), false},
	} {
		c := Command{Action: "send", Filename: x.name, Attachment: x.data}
		if (c.validateAttachment() == nil) != x.ok {
			t.Error(x.name)
		}
	}
}
