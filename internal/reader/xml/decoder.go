// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package xml // import "miniflux.app/v2/internal/reader/xml"

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
	"miniflux.app/v2/internal/reader/encoding"
)

// NewXMLDecoder returns a XML decoder that filters illegal characters.
func NewXMLDecoder(data io.ReadSeeker) *xml.Decoder {
	var decoder *xml.Decoder

	// This is way fasted than io.ReadAll(data) as the buffer can be allocated in one go instead of dynamically grown.
	buffer := &bytes.Buffer{}
	io.Copy(buffer, data)

	if decoded, ok := decodeUTF16(buffer.Bytes()); ok {
		buffer = bytes.NewBuffer(decoded)
		data = bytes.NewReader(decoded)
	}

	if hasUTF8XMLDeclaration(buffer.Bytes()) {
		// The document claims to be UTF-8, so decoder.CharsetReader isn't called.
		// Recover bytes that are plainly not UTF-8 (usually Windows-1252/Latin-1
		// content) instead of silently dropping them, then filter illegal XML
		// characters.
		filteredBytes := filterValidXMLChars(recoverInvalidUTF8Bytes(buffer.Bytes()))

		decoder = xml.NewDecoder(bytes.NewReader(filteredBytes))
	} else {
		data.Seek(0, io.SeekStart)
		decoder = xml.NewDecoder(data)

		// The XML document will be converted to UTF-8 by encoding.CharsetReader
		// Invalid characters will be filtered later via decoder.CharsetReader
		decoder.CharsetReader = charsetReaderFilterInvalidUtf8
	}

	decoder.Entity = xml.HTMLEntity
	decoder.Strict = false

	return decoder
}

// decodeUTF16 converts a UTF-16 document to UTF-8, since encoding/xml reads the
// XML declaration as ASCII. Without a BOM, the leading "<" gives the byte order.
func decodeUTF16(data []byte) ([]byte, bool) {
	var endianness unicode.Endianness
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}), bytes.HasPrefix(data, []byte{'<', 0}):
		endianness = unicode.LittleEndian
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}), bytes.HasPrefix(data, []byte{0, '<'}):
		endianness = unicode.BigEndian
	default:
		return nil, false
	}

	decoded, err := unicode.UTF16(endianness, unicode.UseBOM).NewDecoder().Bytes(data)
	if err != nil {
		return nil, false
	}

	// Stray bytes before a UTF-8 document would decode to CJK instead of markup.
	if trimmed := bytes.TrimSpace(decoded); len(trimmed) < 2 || trimmed[0] != '<' || trimmed[1] >= utf8.RuneSelf {
		return nil, false
	}
	return decoded, true
}

func charsetReaderFilterInvalidUtf8(charset string, input io.Reader) (io.Reader, error) {
	utf8Reader, err := encoding.CharsetReader(charset, input)
	if err != nil {
		return nil, err
	}
	rawData, err := io.ReadAll(utf8Reader)
	if err != nil {
		return nil, fmt.Errorf("xml: unable to read data: %w", err)
	}
	filteredBytes := filterValidXMLChars(rawData)
	return bytes.NewReader(filteredBytes), nil
}

// recoverInvalidUTF8Bytes repairs documents that declare UTF-8 but contain
// bytes that are not valid UTF-8, typically Windows-1252/Latin-1 content.
//
// Valid UTF-8 sequences are kept as-is. Each invalid byte is decoded as
// Windows-1252 when it is defined there; bytes that are undefined in
// Windows-1252 (0x81, 0x8D, 0x8F, 0x90, 0x9D) are dropped rather than passed
// through as C1 control codes, so arbitrary corrupt bytes are not turned into
// content unconditionally.
func recoverInvalidUTF8Bytes(s []byte) []byte {
	if utf8.Valid(s) {
		return s
	}

	recovered := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		r, wid := utf8.DecodeRune(s[i:])
		if r != utf8.RuneError {
			recovered = append(recovered, s[i:i+wid]...)
			i += wid
			continue
		}

		// Bytes below 0x80 are always valid UTF-8, so the invalid byte is a
		// high byte. Windows-1252 maps every defined high byte to a rune above
		// U+009F; undefined ones decode to the C1 control code itself.
		if mapped := charmap.Windows1252.DecodeByte(s[i]); mapped > 0x9F {
			recovered = utf8.AppendRune(recovered, mapped)
		}
		i++
	}
	return recovered
}

// filterValidXMLChars filters inplace invalid XML characters.
// This function is inspired from bytes.Map
func filterValidXMLChars(s []byte) []byte {
	var i uint // declaring it as an uint removes a bound check in the loop.
	var j int

	for i = 0; i < uint(len(s)); {
		wid := 1
		r := rune(s[i])
		if r >= utf8.RuneSelf {
			r, wid = utf8.DecodeRune(s[i:])
		}
		if r != utf8.RuneError {
			if r = filterValidXMLChar(r); r >= 0 {
				utf8.EncodeRune(s[j:], r)
				j += wid
			}
		}
		i += uint(wid)
	}
	return s[:j]
}

// This function is copied from encoding/xml package,
// and is used to check if all the characters are legal.
func filterValidXMLChar(r rune) rune {
	if r == 0x09 ||
		r == 0x0A ||
		r == 0x0D ||
		r >= 0x20 && r <= 0xD7FF ||
		r >= 0xE000 && r <= 0xFFFD ||
		r >= 0x10000 && r <= 0x10FFFF {
		return r
	}
	return -1
}

// This function is copied from encoding/xml's procInst and adapted for []bytes instead of string
func getEncoding(b []byte) []byte {
	// This parsing is somewhat lame and not exact.
	// It works for all actual cases, though.
	idx := bytes.Index(b, []byte("encoding="))
	if idx == -1 {
		return nil
	}
	v := b[idx+len("encoding="):]
	if len(v) == 0 {
		return nil
	}
	if v[0] != '\'' && v[0] != '"' {
		return nil
	}
	idx = bytes.IndexRune(v[1:], rune(v[0]))
	if idx == -1 {
		return nil
	}
	return v[1 : idx+1]
}

func hasUTF8XMLDeclaration(data []byte) bool {
	enc := getEncoding(data)
	return enc == nil || bytes.EqualFold(enc, []byte("utf-8"))
}
