// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
	"errors"
	"fmt"
	"html/template"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Options say which year to gather and what to call it.
type Options struct {
	Title string
	Year  int
	Zone  *time.Location
	// without holds the refs of items somebody left out.
	without map[string]bool
}

const (
	pageLines    = 17 // lines of long text on one page
	contentsRoom = 60 // a titled row takes five, a day three
	songRows     = 6
	peopleRows   = 9
	captionRunes = 68
)

// Page is one page of the book.
type page struct {
	Kind    string // cover, contents, opening, photos, words, day, songs, people
	Number  int
	Foot    string
	Title   string
	Span    string
	Told    string
	Large   bool
	Photos  []*figure
	Said    []saying
	Entries []entryLine
	People  []person
}

type figure struct {
	Src, Caption, Who, Ref string
	Drop                   template.HTML
	item                   *item
}

type saying struct {
	Song, Long           bool
	Topic, Text          string
	Title, Artist        string
	Who, When, Continued string
	Ref                  string
	Drop                 template.HTML
	lines                int
}

// Editing shows the book inside Overlook, with a way to leave things out.
type Editing struct {
	On   bool
	CSRF string
	may  func(ref string) bool
}

func (e *Editing) drop(ref string, page int) template.HTML {
	if e == nil || !e.On || ref == "" || !e.may(ref) {
		return ""
	}
	// #nosec G203 -- both values are escaped.
	return template.HTML(`<form class="drop" method="post" action="/book/leave-out"><input type="hidden" name="csrf" value="` +
		template.HTMLEscapeString(e.CSRF) + `"><button name="ref" value="` + template.HTMLEscapeString(ref) + `">Leave out</button><input type="hidden" name="page" value="` + strconv.Itoa(page) + `"></form>`)
}

type entryLine struct {
	Title  string
	Page   int
	Minor  bool
	Artist string
	Who    string
}

type person struct {
	Name          string
	Photos, Words int
}

type book struct {
	Title  string
	Year   int
	Pages  []*page
	photos []*figure
	Edit   *Editing
	// Omitted counts photos of an occasion left out so it stays readable.
	Omitted int
}

type builder struct {
	book
	zone     *time.Location
	names    map[string]string
	contents []entryLine
}

func (o Options) valid() error {
	if clean(o.Title) == "" || utf8.RuneCountInString(o.Title) > 80 || o.Year < 1900 || o.Year > 9999 || o.Zone == nil {
		return errors.New("give the book a title of up to 80 characters and a year")
	}
	return nil
}

// compose lays out the whole book.
func compose(exports []*Export, o Options) (*book, error) {
	if err := o.valid(); err != nil {
		return nil, err
	}
	b := &builder{book: book{Title: clean(o.Title), Year: o.Year}, zone: o.Zone, names: map[string]string{}}
	var items []*item
	seen := map[string]bool{}
	for _, e := range exports {
		if key := e.App + "\n" + e.Username; seen[key] {
			return nil, fmt.Errorf("two %s exports are from %s", e.App, e.Username)
		} else {
			seen[key] = true
		}
		if b.names[e.Username] == "" || b.names[e.Username] == e.Username {
			b.names[e.Username] = e.Name
		}
		for _, i := range e.items {
			if i.at.In(o.Zone).Year() == o.Year && !o.without[i.ref] {
				items = append(items, i)
			}
		}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("nothing in these exports is from %d", o.Year)
	}
	slices.SortStableFunc(items, byTime)
	occasions := find(exports, items)
	rest := gather(occasions, items, o.Zone)
	// An occasion nobody photographed is told in its place in the year.
	occasions = slices.DeleteFunc(occasions, func(one *occasion) bool {
		if slices.ContainsFunc(one.items, func(i *item) bool { return i.kind == photo }) {
			return false
		}
		rest = append(rest, one.items...)
		return true
	})
	slices.SortStableFunc(rest, byTime)

	cover := b.add(&page{Kind: "cover", Title: b.Title, Large: utf8.RuneCountInString(b.Title) <= 28})
	for _, one := range occasions {
		n := 0
		for n < len(rest) && rest[n].at.Before(one.from) {
			n++
		}
		b.words(rest[:n], "In between")
		rest = rest[n:]
		b.occasion(one)
	}
	b.words(rest, "In between")
	b.songs(items)
	b.people(items)
	cover.Photos = b.coverPhoto(occasions)
	b.addContents()
	return &b.book, nil
}

func (b *builder) add(p *page) *page {
	b.Pages = append(b.Pages, p)
	return p
}

func (b *builder) figure(i *item) *figure {
	f := &figure{Caption: cut(strings.ReplaceAll(i.text, "\n", " "), captionRunes), Who: b.names[i.who], Ref: i.ref, item: i}
	b.photos = append(b.photos, f)
	return f
}

func (b *builder) figures(items []*item) []*figure {
	var out []*figure
	for _, i := range items {
		out = append(out, b.figure(i))
	}
	return out
}

func (b *builder) coverPhoto(occasions []*occasion) []*figure {
	var best *occasion
	for _, o := range occasions {
		if best == nil || (o.title != "") && (best.title == "" || len(o.items) > len(best.items)) {
			best = o
		}
	}
	if best == nil {
		return nil
	}
	return []*figure{b.figure(best.items[slices.IndexFunc(best.items, func(i *item) bool { return i.kind == photo })])}
}

func (b *builder) occasion(o *occasion) {
	var photos, said []*item
	for _, i := range o.items {
		if i.kind == photo {
			photos = append(photos, i)
		} else {
			said = append(said, i)
		}
	}
	slices.SortStableFunc(photos, byTime)
	slices.SortStableFunc(said, byTime)
	first, last := photos[0].at.In(b.zone), photos[len(photos)-1].at.In(b.zone)
	limit := photosPerTitled
	if o.title == "" {
		limit = photosUntitled
	}
	chosen := pick(photos, limit)
	b.Omitted += len(photos) - len(chosen)
	if o.title == "" {
		day := &page{Kind: "day", Title: span(first, last), Foot: first.Format("January"), Photos: b.figures(chosen)}
		b.contents = append(b.contents, entryLine{Title: first.Format("January 2"), Page: len(b.Pages), Minor: true})
		b.add(day)
		if sayings := b.sayings(said); total(sayings) <= 8 {
			day.Said = sayings
		} else {
			b.words(said, day.Foot)
		}
		return
	}
	b.contents = append(b.contents, entryLine{Title: o.title, Page: len(b.Pages)})
	hero := len(chosen) / 2
	b.add(&page{Kind: "opening", Title: o.title, Large: utf8.RuneCountInString(o.title) <= 36, Span: span(first, last),
		Told: b.told(o.items), Photos: b.figures(chosen[hero : hero+1])})
	start := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, b.zone)
	n := 0
	for n < len(said) && said[n].at.Before(start) {
		n++
	}
	b.words(said[:n], o.title)
	left := slices.Concat(chosen[:hero], chosen[hero+1:])
	for len(left) > 0 {
		size := min(4, len(left))
		if len(left) == 5 {
			size = 3
		}
		b.add(&page{Kind: "photos", Foot: o.title, Photos: b.figures(left[:size])})
		left = left[size:]
	}
	b.words(said[n:], o.title)
}

func (b *builder) told(items []*item) string {
	var who []string
	for _, i := range items {
		if name := b.names[i.who]; !slices.Contains(who, name) {
			who = append(who, name)
		}
	}
	slices.Sort(who)
	if len(who) > 6 {
		return fmt.Sprintf("Told by %d people", len(who))
	}
	return "Told by " + inWords(who)
}

func inWords(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func span(from, to time.Time) string {
	switch {
	case from.YearDay() == to.YearDay():
		return from.Format("Monday, January 2")
	case from.Month() == to.Month():
		return from.Format("January 2") + "–" + to.Format("2")
	}
	return from.Format("January 2") + " – " + to.Format("January 2")
}

// words fills pages with what people said, in order.
func (b *builder) words(items []*item, foot string) {
	var now *page
	used := 0
	for _, s := range b.sayings(items) {
		if now == nil || used+s.lines > pageLines {
			now, used = b.add(&page{Kind: "words", Foot: foot}), 0
		}
		now.Said = append(now.Said, s)
		used += s.lines
	}
}

func total(all []saying) int {
	n := 0
	for _, s := range all {
		n += s.lines
	}
	return n
}

// sayings turns items into quotes no longer than a page, splitting long ones.
func (b *builder) sayings(items []*item) []saying {
	var out []saying
	for _, i := range items {
		if i.kind == photo {
			continue
		}
		base := saying{Song: i.kind == song, Topic: cut(i.topic, 120), Title: cut(i.title, 90), Artist: cut(i.artist, 90),
			Who: b.names[i.who], When: i.at.In(b.zone).Format("January 2"), Ref: i.ref}
		if base.Song {
			base.Text = cut(strings.ReplaceAll(i.text, "\n", " "), 280)
			base.lines = 5 + len(wrap(base.Text, 62))
			out = append(out, base)
			continue
		}
		base.Long = utf8.RuneCountInString(i.text) > 95 || strings.Contains(i.text, "\n")
		if !base.Long {
			base.Text, base.lines = i.text, 3+2*len(wrap(i.text, 44))
			out = append(out, base)
			continue
		}
		lines := wrap(i.text, 60)
		for n := 0; n < len(lines); n += pageLines - 4 {
			part := base
			chunk := lines[n:min(n+pageLines-4, len(lines))]
			part.Text, part.lines = strings.TrimSpace(strings.Join(chunk, "")), 4+len(chunk)
			if n > 0 {
				part.Continued, part.Topic = "continued", ""
			}
			out = append(out, part)
		}
	}
	return out
}

// wrap splits text into lines of at most width runes, breaking at spaces
// where it can. Joining the lines gives the text back.
func wrap(text string, width int) []string {
	var out []string
	for _, line := range strings.SplitAfter(text, "\n") {
		runes := []rune(line)
		for len(runes) > width {
			at := width
			for k := width; k > width/2; k-- {
				if runes[k-1] == ' ' {
					at = k
					break
				}
			}
			out = append(out, string(runes[:at]))
			runes = runes[at:]
		}
		if len(runes) > 0 {
			out = append(out, string(runes))
		}
	}
	return out
}

func (b *builder) songs(items []*item) {
	var rows []entryLine
	for _, i := range items {
		if i.kind == song {
			rows = append(rows, entryLine{Title: cut(i.title, 70), Artist: cut(i.artist, 70), Who: b.names[i.who] + ", " + i.at.In(b.zone).Format("January 2")})
		}
	}
	if len(rows) > 0 {
		b.contents = append(b.contents, entryLine{Title: "The songs", Page: len(b.Pages)})
	}
	for chunk := range slices.Chunk(rows, songRows) {
		b.add(&page{Kind: "songs", Title: "The songs", Foot: "The songs", Entries: chunk})
	}
}

func (b *builder) people(items []*item) {
	count := map[string]*person{}
	var order []string
	for _, i := range items {
		p := count[i.who]
		if p == nil {
			p = &person{Name: b.names[i.who]}
			count[i.who] = p
			order = append(order, i.who)
		}
		if i.kind == photo {
			p.Photos++
		} else {
			p.Words++
		}
	}
	slices.Sort(order)
	for chunk := range slices.Chunk(order, peopleRows) {
		p := b.add(&page{Kind: "people", Title: "Who made this book"})
		for _, who := range chunk {
			p.People = append(p.People, *count[who])
		}
	}
}

// addContents puts the contents after the cover and numbers every page.
func (b *builder) addContents() {
	var front []*page
	room := 0
	for _, row := range b.contents {
		size := 5
		if row.Minor {
			size = 3
		}
		if room < size {
			front = append(front, &page{Kind: "contents", Title: "This year"})
			room = contentsRoom
		}
		room -= size
		row.Title = cut(row.Title, 60)
		p := front[len(front)-1]
		p.Entries = append(p.Entries, row)
	}
	for _, p := range front {
		for n := range p.Entries {
			p.Entries[n].Page += len(front) + 1
		}
	}
	b.Pages = slices.Insert(b.Pages, 1, front...)
	for n, p := range b.Pages {
		p.Number = n + 1
	}
}
