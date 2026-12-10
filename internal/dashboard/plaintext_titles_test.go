// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"testing/quick"
	"time"
	"unicode"
	"unicode/utf8"
)

// TestFeedTitlesCannotReorderOrHideText checks that a publisher's headline
// loses bidirectional overrides, byte order marks and control characters,
// and is cut to the headline limit.
func TestFeedTitlesCannotReorderOrHideText(t *testing.T) {
	base, _ := url.Parse("https://example.org/feed.xml")
	for _, test := range []struct{ title, want string }{
		{"Bank \u202egnp.exe\u202c notice", "Bank gnp.exe notice"},
		{"\ufeffQuiet\u2066 start\u2069", "Quiet start"},
		{"Line\u2028break\u0085here", "Line break here"},
		{"Bell\u0080\u009b31m ring", "Bell 31m ring"},
		{"\u202e\u202d", ""},
		{strings.Repeat("é", 300), strings.Repeat("é", maxHeadlineRunes)},
	} {
		xml := `<rss><channel><item><title>` + test.title + `</title><link>/a</link></item></channel></rss>`
		got, err := parseFeed(strings.NewReader(xml), base)
		if err != nil {
			t.Fatal(err)
		}
		if test.want == "" {
			if len(got) != 0 {
				t.Fatalf("an invisible title was kept: %q", got[0].Title)
			}
			continue
		}
		if len(got) != 1 || got[0].Title != test.want {
			t.Fatalf("%q became %#v", test.title, got)
		}
	}
}

// TestFeedTitlesStayOneShortVisibleLine is a property over any title text.
func TestFeedTitlesStayOneShortVisibleLine(t *testing.T) {
	base, _ := url.Parse("https://example.org/feed.xml")
	property := func(title string) bool {
		var escaped strings.Builder
		for _, r := range strings.ToValidUTF8(title, "") {
			if r == 0 || (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0xfffe || r == 0xffff || (r >= 0xd800 && r <= 0xdfff) {
				continue // not allowed in XML at all
			}
			fmt.Fprintf(&escaped, "&#%d;", r)
		}
		got, err := parseFeed(strings.NewReader(`<rss><channel><item><title>`+escaped.String()+`</title><link>/a</link></item></channel></rss>`), base)
		if err != nil {
			return false
		}
		for _, headline := range got {
			if utf8.RuneCountInString(headline.Title) > maxHeadlineRunes || headline.Title != strings.TrimSpace(headline.Title) ||
				strings.ContainsFunc(headline.Title, func(r rune) bool {
					return unicode.IsControl(r) || r == '\u202e' || r == '\ufeff' || r == '\u2028'
				}) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCalendarLabelsAreOneShortLine(t *testing.T) {
	events := "BEGIN:VEVENT\nUID:a\nDTSTART:20270318T010000Z\nSUMMARY:  Dentist\\n\\n\u202eappointment  \nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:b\nDTSTART:20270319T010000Z\nSUMMARY:" + strings.Repeat("a", 200) + "\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:c\nDTSTART:20270320T010000Z\nSUMMARY:\u2066\u2069\nEND:VEVENT"
	document, err := parseCalendarFeed(strings.NewReader(calendarFixture(events)))
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := document.upcoming(time.Date(2027, 3, 17, 0, 0, 0, 0, time.UTC), time.UTC)
	if len(entries) != 3 {
		t.Fatalf("%d entries", len(entries))
	}
	for i, want := range []string{"Dentist appointment", strings.Repeat("a", 160), "Untitled event"} {
		if entries[i].Label != want {
			t.Errorf("label %d is %q, want %q", i, entries[i].Label, want)
		}
	}
}
