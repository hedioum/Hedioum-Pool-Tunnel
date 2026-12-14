package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestQR(t *testing.T) {
	text := strings.Repeat("AbCd-_09", 40)
	var code bytes.Buffer
	if err := qrCode(strings.NewReader(text), &code); err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(code.String(), "\n")
	n := len(rows) + 8 // the quiet zone
	img := image.NewGray(image.Rect(0, 0, n*5, n*5))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for y, row := range rows {
		if len(row) != len(rows) {
			t.Fatalf("row %d has %d modules of %d", y, len(row), len(rows))
		}
		for x, c := range row {
			for i := range 25 {
				if c == '1' {
					img.SetGray((x+4)*5+i%5, (y+4)*5+i/5, color.Gray{})
				}
			}
		}
	}
	var pic, got bytes.Buffer
	_ = png.Encode(&pic, img)
	if err := readQR(&pic, &got); err != nil || got.String() != text {
		t.Errorf("%q %v", got.String(), err)
	}
	pic.Reset()
	_ = png.Encode(&pic, image.NewGray(image.Rect(0, 0, 50, 50)))
	if err := readQR(&pic, &got); err != nil {
		t.Error("a picture without a code is no failure", err)
	}
	if readQR(strings.NewReader("text"), &got) == nil {
		t.Error("text passed as a picture")
	}
}
