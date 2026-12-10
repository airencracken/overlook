// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"unicode/utf8"

	"github.com/airencracken/comfylib/plaintext"
)

// itemText cleans one line of display text that another app sent for a
// single item in a widget, such as a song title or a conversation name.
//
// Text of up to sourceMax runes, the most the app itself stores, is cleaned
// with plaintext.Line: tabs and line breaks become spaces, and control and
// bidirectional characters are dropped. It is then cut to displayMax runes.
// Longer text, or text with nothing visible left, makes the item unusable, so
// ok is false and the caller leaves that item out while the rest of the card
// still shows. An optional field may be empty.
func itemText(raw string, sourceMax, displayMax int, optional bool) (string, bool) {
	if utf8.RuneCountInString(raw) > sourceMax {
		return "", false
	}
	clean := plaintext.Line(raw, displayMax)
	return clean, clean != "" || optional
}
