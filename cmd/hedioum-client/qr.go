package main

import (
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// qrCode draws the text from in as a PNG.
func qrCode(in io.Reader, out io.Writer) error {
	text, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return err
	}
	m, err := qrcode.NewQRCodeWriter().Encode(string(text), gozxing.BarcodeFormat_QR_CODE, 640, 640,
		map[gozxing.EncodeHintType]any{gozxing.EncodeHintType_MARGIN: 2})
	if err != nil {
		return err
	}
	img := image.NewPaletted(image.Rect(0, 0, m.GetWidth(), m.GetHeight()), color.Palette{color.White, color.Black})
	for y := range m.GetHeight() {
		for x := range m.GetWidth() {
			if m.Get(x, y) {
				img.SetColorIndex(x, y, 1)
			}
		}
	}
	return png.Encode(out, img)
}

// readQR prints the text of the QR code in the picture from in.
func readQR(in io.Reader, out io.Writer) error {
	img, _, err := image.Decode(io.LimitReader(in, 32<<20))
	if err != nil {
		return errors.New("not a picture")
	}
	b, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return err
	}
	r, err := qrcode.NewQRCodeReader().Decode(b, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true})
	if err != nil {
		return errors.New("no QR code in this picture")
	}
	_, err = io.WriteString(out, r.GetText())
	return err
}
