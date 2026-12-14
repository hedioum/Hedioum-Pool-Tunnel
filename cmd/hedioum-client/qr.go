package main

import (
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// qrCode prints the text from in as a QR code: a line of 0 and 1 per row of modules.
func qrCode(in io.Reader, out io.Writer) error {
	text, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return err
	}
	m, err := qrcode.NewQRCodeWriter().Encode(string(text), gozxing.BarcodeFormat_QR_CODE, 0, 0,
		map[gozxing.EncodeHintType]any{gozxing.EncodeHintType_MARGIN: 0})
	if err != nil {
		return err
	}
	var b []byte
	for y := range m.GetHeight() {
		if y > 0 {
			b = append(b, '\n')
		}
		for x := range m.GetWidth() {
			if m.Get(x, y) {
				b = append(b, '1')
			} else {
				b = append(b, '0')
			}
		}
	}
	_, err = out.Write(b)
	return err
}

// readQR prints the text of the QR code in the picture from in, or nothing without one.
func readQR(in io.Reader, out io.Writer) error {
	img, _, err := image.Decode(io.LimitReader(in, 32<<20))
	if err != nil {
		return errors.New("not a picture")
	}
	b, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return err
	}
	if r, err := qrcode.NewQRCodeReader().Decode(b, map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true}); err == nil {
		_, err = io.WriteString(out, r.GetText())
		return err
	}
	return nil
}
