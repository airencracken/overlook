// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import "time"

// The Sunday paper prints the same kind of things as the book and shares its
// care with them.

// Clean drops control and direction characters from text a member wrote,
// leaves only the site of each web address, and hides keys and share codes.
func Clean(text string) string { return clean(text) }

// Redraw draws a photo again, upright and at most longest pixels on a side,
// as a JPEG. Nothing but the picture survives.
func Redraw(data []byte, longest int) ([]byte, error) {
	out, _, err := redraw(data, 0, longest)
	return out, err
}

// Span names the days from from to to, such as "December 20–26".
func Span(from, to time.Time) string { return span(from, to) }
