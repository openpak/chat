package service

import (
	"bytes"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxTextAttachmentBytes  = 1 << 20 // 1 MiB
	maxMediaAttachmentBytes = 4 << 20 // 4 MiB
	maxGifFrames            = 180
	maxGifDim               = 1280
	maxGifFramePixels       = 2_000_000
	maxGifTotalPixels       = 32_000_000
)

var safeFile = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_. ()-]{0,95}$`)

func (c *Command) validateAttachment() error {
	if c.Filename == "" && c.Attachment == nil {
		return nil
	}
	if c.Action != "send" || c.Capacity != 0 || !safeFile.MatchString(c.Filename) || len(c.Attachment) == 0 || len(c.Attachment) > maxMediaAttachmentBytes {
		return ErrCommunity
	}
	ext := strings.ToLower(path.Ext(c.Filename))
	if ext == ".txt" || ext == ".log" {
		if len(c.Attachment) > maxTextAttachmentBytes || !utf8.Valid(c.Attachment) || bytes.IndexByte(c.Attachment, 0) >= 0 {
			return ErrCommunity
		}
		return nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(c.Attachment))
	if err != nil {
		return ErrCommunity
	}
	if format == "gif" && ext == ".gif" {
		if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxGifDim || cfg.Height > maxGifDim || cfg.Width*cfg.Height > maxGifFramePixels {
			return ErrCommunity
		}
		g, err := gif.DecodeAll(bytes.NewReader(c.Attachment))
		if err != nil || len(g.Image) < 1 || len(g.Image) > maxGifFrames {
			return ErrCommunity
		}
		var totalPixels int64
		for _, frame := range g.Image {
			if frame == nil {
				return ErrCommunity
			}
			b := frame.Bounds()
			fw, fh := b.Dx(), b.Dy()
			if fw < 1 || fh < 1 || fw > maxGifDim || fh > maxGifDim {
				return ErrCommunity
			}
			totalPixels += int64(fw) * int64(fh)
			if totalPixels > maxGifTotalPixels {
				return ErrCommunity
			}
		}
		var clean bytes.Buffer
		if err := gif.EncodeAll(&clean, g); err != nil || clean.Len() == 0 || clean.Len() > maxMediaAttachmentBytes {
			return ErrCommunity
		}
		c.Attachment = clean.Bytes()
		return nil
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 8000000 || !(format == "png" && ext == ".png" || format == "jpeg" && (ext == ".jpg" || ext == ".jpeg")) {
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
	if err != nil || clean.Len() == 0 || clean.Len() > maxMediaAttachmentBytes {
		return ErrCommunity
	}
	c.Attachment = clean.Bytes()
	return nil
}
