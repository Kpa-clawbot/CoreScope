package main

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// PostgreSQL refuses text that is not valid UTF-8 or holds a NUL (SQLSTATE
// 22021) and the row is lost; SQLite keeps the bytes. Neither backend is
// handed such text: it is repaired where outside bytes become strings, so
// both store the same. Those places are the MQTT topic (dbText), the JSON
// from outside, an MQTT payload or the key catalogue (withoutNULEscapes;
// encoding/json itself decodes an invalid byte as U+FFFD), and the advert
// name (decodeAdvert).

// dbText returns s as valid UTF-8 without NUL. Each invalid byte becomes
// U+FFFD, as in sanitizeName and encoding/json; a NUL is dropped, as in
// clampObserverField. A clean string, the usual case, is returned as it is.
func dbText(s string) string {
	if utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s { // an invalid byte ranges as U+FFFD
		if r != 0 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var nulEscape = []byte(`\u0000`)

// withoutNULEscapes returns the JSON document doc without its \u0000 escapes:
// the only way a NUL gets into a decoded string, since JSON forbids the raw
// byte. Where one has been seen it was padding, a repeater's reply relayed
// with its AES block padding (handleClientRegions), so it is dropped and not
// replaced. A document without one, the usual case, is returned as it is.
func withoutNULEscapes(doc []byte) []byte {
	if !bytes.Contains(doc, nulEscape) {
		return doc
	}
	out := make([]byte, 0, len(doc))
	for i := 0; i < len(doc); i++ {
		if doc[i] != '\\' {
			out = append(out, doc[i])
			continue
		}
		if bytes.HasPrefix(doc[i:], nulEscape) {
			i += len(nulEscape) - 1
			continue
		}
		// Any other escape is copied whole, so the second \ of \\ is not
		// read as the start of one.
		out = append(out, doc[i])
		if i++; i < len(doc) {
			out = append(out, doc[i])
		}
	}
	return out
}
