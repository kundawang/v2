// SPDX-FileCopyrightText: Copyright The Miniflux Authors. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package xml // import "miniflux.app/v2/internal/reader/xml"

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/unicode"
)

func TestXMLDocumentWithISO88591Encoding(t *testing.T) {
	fp, err := os.Open("testdata/iso88591.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer fp.Close()

	type myXMLDocument struct {
		XMLName xml.Name `xml:"note"`
		To      string   `xml:"to"`
		From    string   `xml:"from"`
	}

	var doc myXMLDocument

	decoder := NewXMLDecoder(fp)
	err = decoder.Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}

	expectedTo := "Anaïs"
	expectedFrom := "Jürgen"

	if doc.To != expectedTo {
		t.Errorf(`Incorrect "to" field, expected: %q, got: %q`, expectedTo, doc.To)
	}
	if doc.From != expectedFrom {
		t.Errorf(`Incorrect "from" field, expected: %q, got: %q`, expectedFrom, doc.From)
	}
}

func TestXMLDocumentWithISO88591FileEncodingButUTF8Prolog(t *testing.T) {
	fp, err := os.Open("testdata/iso88591_utf8_mismatch.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer fp.Close()

	type myXMLDocument struct {
		XMLName xml.Name `xml:"note"`
		To      string   `xml:"to"`
		From    string   `xml:"from"`
	}

	var doc myXMLDocument

	decoder := NewXMLDecoder(fp)
	err = decoder.Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}

	// The document declares UTF-8 but contains Latin-1 bytes: they are
	// recovered as Windows-1252 instead of being stripped out.
	expectedTo := "Anaïs"
	expectedFrom := "Jürgen"

	if doc.To != expectedTo {
		t.Errorf(`Incorrect "to" field, expected: %q, got: %q`, expectedTo, doc.To)
	}
	if doc.From != expectedFrom {
		t.Errorf(`Incorrect "from" field, expected: %q, got: %q`, expectedFrom, doc.From)
	}
}

func TestXMLDocumentWithMixedLatin1AndUTF8Content(t *testing.T) {
	fp, err := os.Open("testdata/utf8_mixed_latin1.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer fp.Close()

	type myXMLDocument struct {
		XMLName xml.Name `xml:"note"`
		To      string   `xml:"to"`
		From    string   `xml:"from"`
		Subject string   `xml:"subject"`
	}

	var doc myXMLDocument

	decoder := NewXMLDecoder(fp)
	err = decoder.Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}

	// Stray Latin-1 bytes are recovered while genuine UTF-8 sequences are kept as-is.
	if doc.To != "Anaïs" {
		t.Errorf(`Incorrect "to" field, expected: %q, got: %q`, "Anaïs", doc.To)
	}
	if doc.From != "Jürgen" {
		t.Errorf(`Incorrect "from" field, expected: %q, got: %q`, "Jürgen", doc.From)
	}
	if doc.Subject != "Café 中文" {
		t.Errorf(`Incorrect "subject" field, expected: %q, got: %q`, "Café 中文", doc.Subject)
	}
}

func TestXMLDocumentWithUTF8PrologAndUnrecoverableBytes(t *testing.T) {
	type myxml struct {
		XMLName xml.Name `xml:"rss"`
		Title   string   `xml:"title"`
	}

	testCases := []struct {
		name     string
		title    string
		expected string
	}{
		{
			// Bytes undefined in Windows-1252 are dropped, not passed through as C1 controls.
			name:     "undefined windows-1252 bytes",
			title:    "A\x81B\x8dC\x8fD\x90E\x9dF",
			expected: "ABCDEF",
		},
		{
			// Illegal XML control characters are still filtered when recovery kicks in.
			name:     "illegal control character with latin-1 byte",
			title:    "Caf\xe9\x10",
			expected: "Café",
		},
		{
			// A valid UTF-8 document is left untouched.
			name:     "valid UTF-8",
			title:    "Café 中文 😀",
			expected: "Café 中文 😀",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			data := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><title>` + tc.title + `</title></rss>`

			var x myxml
			if err := NewXMLDecoder(strings.NewReader(data)).Decode(&x); err != nil {
				t.Fatal(err)
			}
			if x.Title != tc.expected {
				t.Errorf("Incorrect entry title, expected: %q, got: %q", tc.expected, x.Title)
			}
		})
	}
}

func TestXMLDocumentWithKOI8REncoding(t *testing.T) {
	fp, err := os.Open("testdata/koi8r.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer fp.Close()

	type item struct {
		Title       string `xml:"title"`
		Description string `xml:"description"`
	}

	type channel struct {
		Title       string `xml:"title"`
		Description string `xml:"description"`
		Items       []item `xml:"item"`
	}

	type rss struct {
		XMLName xml.Name `xml:"rss"`
		Channel channel  `xml:"channel"`
	}

	var doc rss

	decoder := NewXMLDecoder(fp)
	err = decoder.Decode(&doc)
	if err != nil {
		t.Fatal(err)
	}

	if doc.Channel.Title != "Пример RSS ленты" {
		t.Errorf("Incorrect channel title, expected: %q, got: %q", "Пример RSS ленты", doc.Channel.Title)
	}

	if doc.Channel.Description != "Тестовая лента в кодировке KOI8-R" {
		t.Errorf("Incorrect channel description, expected: %q, got: %q", "Тестовая лента в кодировке KOI8-R", doc.Channel.Description)
	}

	if len(doc.Channel.Items) != 2 {
		t.Fatalf("Incorrect number of items, expected: %d, got: %d", 2, len(doc.Channel.Items))
	}

	if doc.Channel.Items[0].Title != "Первая новость" {
		t.Errorf("Incorrect first item title, expected: %q, got: %q", "Первая новость", doc.Channel.Items[0].Title)
	}

	if !strings.Contains(doc.Channel.Items[0].Description, "Привет мир! Ёжик, чай, Москва, Санкт-Петербург.") {
		t.Errorf("First item description does not contain expected text, got: %q", doc.Channel.Items[0].Description)
	}

	if !strings.Contains(doc.Channel.Items[1].Description, "Проверка специальных символов") {
		t.Errorf("Second item description does not contain expected text, got: %q", doc.Channel.Items[1].Description)
	}
}

func TestXMLDocumentWithIllegalUnicodeCharacters(t *testing.T) {
	type myxml struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Title   string   `xml:"title"`
	}

	expected := "Title & 中文标题"
	data := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><title>Title & 中文%s标题</title></rss>`, "\x10")
	reader := strings.NewReader(data)

	var x myxml

	decoder := NewXMLDecoder(reader)
	err := decoder.Decode(&x)
	if err != nil {
		t.Error(err)
		return
	}
	if x.Title != expected {
		t.Errorf("Incorrect entry title, expected: %s, got: %s", expected, x.Title)
	}
}

func TestXMLDocumentWindows251EncodedWithIllegalCharacters(t *testing.T) {
	type myxml struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Title   string   `xml:"title"`
	}

	expected := "Title & 中文标题"
	data := fmt.Sprintf(`<?xml version="1.0" encoding="windows-1251"?><rss version="2.0"><title>Title & 中文%s标题</title></rss>`, "\x10")
	reader := strings.NewReader(data)

	var x myxml

	decoder := NewXMLDecoder(reader)
	err := decoder.Decode(&x)
	if err != nil {
		t.Error(err)
		return
	}
	if x.Title != expected {
		t.Errorf("Incorrect entry title, expected: %s, got: %s", expected, x.Title)
	}
}

func TestXMLDocumentWithIncorrectEncodingField(t *testing.T) {
	type myxml struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Title   string   `xml:"title"`
	}

	expected := "Title & 中文标题"
	data := fmt.Sprintf(`<?xml version="1.0" encoding="invalid"?><rss version="2.0"><title>Title & 中文%s标题</title></rss>`, "\x10")
	reader := strings.NewReader(data)

	var x myxml

	decoder := NewXMLDecoder(reader)
	err := decoder.Decode(&x)
	if err != nil {
		t.Error(err)
		return
	}
	if x.Title != expected {
		t.Errorf("Incorrect entry title, expected: %s, got: %s", expected, x.Title)
	}
}

func TestXMLDocumentWithUTF16Encoding(t *testing.T) {
	type myXMLDocument struct {
		XMLName xml.Name `xml:"note"`
		To      string   `xml:"to"`
		From    string   `xml:"from"`
	}

	encodings := map[string]encoding.Encoding{
		"little endian with BOM":    unicode.UTF16(unicode.LittleEndian, unicode.UseBOM),
		"big endian with BOM":       unicode.UTF16(unicode.BigEndian, unicode.UseBOM),
		"little endian without BOM": unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM),
		"big endian without BOM":    unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM),
	}
	documents := map[string]string{
		"with prolog":    `<?xml version="1.0" encoding="utf-16"?><note><to>Anaïs</to><from>Jürgen 😀</from></note>`,
		"without prolog": `<note><to>Anaïs</to><from>Jürgen 😀</from></note>`,
	}

	for encodingName, enc := range encodings {
		for documentName, document := range documents {
			t.Run(encodingName+" "+documentName, func(t *testing.T) {
				data, err := enc.NewEncoder().Bytes([]byte(document))
				if err != nil {
					t.Fatal(err)
				}

				var doc myXMLDocument
				if err := NewXMLDecoder(bytes.NewReader(data)).Decode(&doc); err != nil {
					t.Fatal(err)
				}

				if doc.To != "Anaïs" {
					t.Errorf(`Incorrect "to" field, got: %q`, doc.To)
				}
				if doc.From != "Jürgen 😀" {
					t.Errorf(`Incorrect "from" field, got: %q`, doc.From)
				}
			})
		}
	}
}

func TestXMLDocumentWithStrayBytesBeforeUTF8Document(t *testing.T) {
	type myXMLDocument struct {
		XMLName xml.Name `xml:"note"`
		To      string   `xml:"to"`
	}

	document := `<note><to>Anaïs</to></note>`
	prefixes := map[string]string{
		"little endian BOM": "\xFF\xFE",
		"big endian BOM":    "\xFE\xFF",
		"NUL":               "\x00",
	}

	for name, prefix := range prefixes {
		t.Run(name, func(t *testing.T) {
			var doc myXMLDocument
			if err := NewXMLDecoder(strings.NewReader(prefix + document)).Decode(&doc); err != nil {
				t.Fatal(err)
			}
			if doc.To != "Anaïs" {
				t.Errorf(`Incorrect "to" field, got: %q`, doc.To)
			}
		})
	}

	t.Run("NUL after the first character", func(t *testing.T) {
		var doc myXMLDocument
		if err := NewXMLDecoder(strings.NewReader("<\x00" + document[1:])).Decode(&doc); err != nil {
			t.Fatal(err)
		}
		if doc.To != "Anaïs" {
			t.Errorf(`Incorrect "to" field, got: %q`, doc.To)
		}
	})
}

func TestFilterValidXMLCharsWithInvalidUTF8Sequence(t *testing.T) {
	// Create input with invalid UTF-8 sequence
	input := []byte{0x41, 0xC0, 0xAF, 0x42} // 'A', invalid UTF-8, 'B'

	filtered := filterValidXMLChars(input)

	// The function would replace invalid UTF-8 with replacement char
	// rather than properly filtering
	if utf8.Valid(filtered) {
		r, _ := utf8.DecodeRune(filtered[1:])
		if r == utf8.RuneError {
			t.Error("Invalid UTF-8 was not properly filtered")
		}
	}
}

func FuzzFilterValidXMLChars(f *testing.F) {
	f.Fuzz(func(t *testing.T, s []byte) {
		filterValidXMLChars(s)
	})
}
