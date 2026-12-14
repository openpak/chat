package service

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

var safeFile = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_. ()-]{0,95}$`)

func (c *Command) validateAttachment() error {
	if c.Filename == "" && c.Attachment == nil {
		return nil
	}
	if c.Action != "send" || c.Capacity != 0 || !safeFile.MatchString(c.Filename) || len(c.Attachment) == 0 || len(c.Attachment) > 1<<20 {
		return ErrCommunity
	}
	ext := strings.ToLower(path.Ext(c.Filename))
	if ext == ".txt" || ext == ".log" {
		if !utf8.Valid(c.Attachment) || bytes.IndexByte(c.Attachment, 0) >= 0 {
			return ErrCommunity
		}
		return nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(c.Attachment))
	if err != nil || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 8000000 || !(format == "png" && ext == ".png" || format == "jpeg" && (ext == ".jpg" || ext == ".jpeg")) {
		return ErrCommunity
	}
	im, _, err := image.Decode(bytes.NewReader(c.Attachment))
	if err != nil {
		return ErrCommunity
	}
	var clean bytes.Buffer
	if format == "png" {
		err = png.Encode(&clean, im)
	} else {
		err = jpeg.Encode(&clean, im, &jpeg.Options{Quality: 90})
	}
	if err != nil || clean.Len() > 1<<20 {
		return ErrCommunity
	}
	c.Attachment = clean.Bytes()
	return nil
}
