// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
)

const (
	maxPhotoPixels = 51_000_000
	// bookPixels is the longer side of a printed photo: 210 mm at 250 dots an
	// inch, with a little to spare.
	bookPixels = 2200
)

var errPhoto = errors.New("the photo could not be read")

// prepare redraws a photo upright at book size. Nothing but the picture
// survives, so the book never carries where a photo was taken.
func prepare(data []byte, turn int) ([]byte, image.Point, error) {
	return redraw(data, turn, bookPixels)
}

func redraw(data []byte, turn, longest int) ([]byte, image.Point, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > maxPhotoPixels/config.Height {
		return nil, image.Point{}, errPhoto
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, image.Point{}, errPhoto
	}
	small := shrink(picture, longest)
	small = quarterTurns(upright(small, orientation(data)), turn/90)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, small, &jpeg.Options{Quality: 88}); err != nil {
		return nil, image.Point{}, err
	}
	return out.Bytes(), small.Bounds().Size(), nil
}

// shrink averages the pixels each new one covers, over white.
func shrink(in image.Image, longest int) *image.RGBA {
	b := in.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := w, h
	if side := max(w, h); side > longest {
		nw, nh = max(1, w*longest/side), max(1, h*longest/side)
	}
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := range nh {
		y0, y1 := y*h/nh, max((y+1)*h/nh, y*h/nh+1)
		for x := range nw {
			x0, x1 := x*w/nw, max((x+1)*w/nw, x*w/nw+1)
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := in.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			white := 0xffff - a/n
			out.SetRGBA(x, y, color.RGBA{uint8((r/n + white) >> 8), uint8((g/n + white) >> 8), uint8((bl/n + white) >> 8), 255})
		}
	}
	return out
}

func quarterTurns(in *image.RGBA, turns int) *image.RGBA {
	for range ((turns % 4) + 4) % 4 {
		b := in.Bounds()
		out := image.NewRGBA(image.Rect(0, 0, b.Dy(), b.Dx()))
		for y := range b.Dy() {
			for x := range b.Dx() {
				out.SetRGBA(b.Dy()-1-y, x, in.RGBAAt(x, y))
			}
		}
		in = out
	}
	return in
}

func mirror(in *image.RGBA) *image.RGBA {
	b := in.Bounds()
	out := image.NewRGBA(b)
	for y := range b.Dy() {
		for x := range b.Dx() {
			out.SetRGBA(b.Dx()-1-x, y, in.RGBAAt(x, y))
		}
	}
	return out
}

// upright undoes a camera's EXIF orientation, 1 to 8.
func upright(in *image.RGBA, o int) *image.RGBA {
	switch o {
	case 2, 4, 5, 7:
		in = mirror(in)
	}
	return quarterTurns(in, map[int]int{3: 2, 4: 2, 5: 3, 6: 1, 7: 1, 8: 3}[o])
}

// orientation reads the EXIF orientation of a JPEG, or 1.
func orientation(data []byte) int {
	r := bytes.NewReader(data)
	var mark [2]byte
	if _, err := io.ReadFull(r, mark[:]); err != nil || mark != [2]byte{0xff, 0xd8} {
		return 1
	}
	for {
		var head [4]byte
		if _, err := io.ReadFull(r, head[:]); err != nil || head[0] != 0xff || head[1] == 0xda {
			return 1
		}
		size := int(binary.BigEndian.Uint16(head[2:])) - 2
		if size < 0 || size > r.Len() {
			return 1
		}
		segment := make([]byte, size)
		if _, err := io.ReadFull(r, segment); err != nil {
			return 1
		}
		if head[1] == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return exifOrientation(segment[6:])
		}
	}
}

func exifOrientation(tiff []byte) int {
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
	for n := range int64(order.Uint16(tiff[at:])) {
		field := at + 2 + n*12
		if field+12 > int64(len(tiff)) {
			return 1
		}
		if order.Uint16(tiff[field:]) == 0x0112 {
			if o := int(order.Uint16(tiff[field+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 1
		}
	}
	return 1
}
