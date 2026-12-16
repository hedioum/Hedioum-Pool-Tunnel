//go:build android

package main

import (
	"strings"
	"unicode/utf16"
)

const hex = "0123456789abcdef"

// ascii escapes everything else in a JSON text.
func ascii(b []byte) string {
	var s strings.Builder
	for _, r := range string(b) {
		if r < 0x80 {
			s.WriteRune(r)
			continue
		}
		for _, u := range utf16.AppendRune(nil, r) {
			s.WriteString(`\u`)
			for shift := 12; shift >= 0; shift -= 4 {
				s.WriteByte(hex[u>>shift&15])
			}
		}
	}
	return s.String()
}
