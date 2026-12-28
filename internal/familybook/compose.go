// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// longestOccasion keeps a year-long album such as "Garden" from
	// swallowing everything that happened during it.
	longestOccasion = 16 * 24 * time.Hour
	longestRun      = 4 * 24 * time.Hour
	photosPerTitled = 17
	photosUntitled  = 3
	planAhead       = 25 * 24 * time.Hour
)

// occasion is a stretch of time that evidence says belonged together: an
// event, an album, or photos taken close to one another.
type occasion struct {
	title    string
	rank     int // 0 an event, 1 an album, 2 photos alone
	from, to time.Time
	items    []*item
}

// find lists the year's occasions in order.
func find(exports []*Export, items []*item) []*occasion {
	var all []*occasion
	taken := map[*item]bool{}
	for _, i := range items {
		taken[i] = i.kind == photo
	}
	for _, e := range exports {
		for _, v := range e.events {
			all = append(all, &occasion{title: v.title, from: v.start.Add(-9 * time.Hour), to: v.start.Add(30 * time.Hour)})
		}
		for _, a := range e.albums {
			var in []*item
			for _, p := range a.photos {
				if taken[p] {
					in = append(in, p)
				}
			}
			if len(in) == 0 {
				continue
			}
			slices.SortStableFunc(in, byTime)
			from, to := in[0].at, in[len(in)-1].at
			if to.Sub(from) <= longestOccasion {
				all = append(all, &occasion{title: a.title, rank: 1, from: from, to: to})
			}
		}
	}
	var run *occasion
	for _, i := range items {
		if i.kind != photo {
			continue
		}
		if run == nil || i.at.Sub(run.to) > 30*time.Hour || i.at.Sub(run.from) > longestRun {
			run = &occasion{rank: 2, from: i.at}
			all = append(all, run)
		}
		run.to = i.at
	}
	slices.SortStableFunc(all, func(a, b *occasion) int {
		return cmp.Or(a.from.Compare(b.from), a.to.Compare(b.to), cmp.Compare(a.rank, b.rank), cmp.Compare(a.title, b.title))
	})
	var merged []*occasion
	for _, o := range all {
		if n := len(merged); n > 0 && merged[n-1].joins(o) {
			merged[n-1].join(o)
			continue
		}
		merged = append(merged, o)
	}
	return merged
}

func byTime(a, b *item) int { return a.at.Compare(b.at) }

func (o *occasion) joins(next *occasion) bool {
	if next.to.Sub(o.from) > longestOccasion {
		return false
	}
	gap := 12 * time.Hour
	if o.title != "" && strings.EqualFold(o.title, next.title) {
		gap = 72 * time.Hour // two people's albums of one trip
	}
	return !next.from.After(o.to.Add(gap))
}

func (o *occasion) join(next *occasion) {
	if next.to.After(o.to) {
		o.to = next.to
	}
	if next.rank < o.rank {
		o.rank, o.title = next.rank, next.title
	}
}

// gather puts each item with its occasion and returns the rest.
func gather(occasions []*occasion, items []*item, zone *time.Location) []*item {
	keys := make([]map[string]bool, len(occasions))
	for n, o := range occasions {
		if o.title == "" {
			continue
		}
		keys[n] = keywords(o.title)
		if day := o.from.Add(9 * time.Hour).In(zone).Day(); o.rank == 0 {
			keys[n][ordinals[day]] = true
			keys[n][strconv.Itoa(day)+suffix(day)] = true
		}
	}
	var rest []*item
	for _, i := range items {
		home := -1
		for n, o := range occasions {
			if !i.at.Before(o.from.Add(-14*time.Hour)) && !i.at.After(o.to.Add(16*time.Hour)) {
				home = n
				break
			}
		}
		// People also talk about an occasion beforehand, and name it.
		if home < 0 && (i.kind == post || i.kind == talk) {
			said := keywords(i.text + " " + i.topic)
			for n, o := range occasions {
				if ahead := o.from.Sub(i.at); ahead > 0 && ahead < planAhead && shares(keys[n], said) {
					home = n
					break
				}
			}
		}
		if home < 0 {
			rest = append(rest, i)
			continue
		}
		occasions[home].items = append(occasions[home].items, i)
	}
	return rest
}

var word = regexp.MustCompile(`[\p{L}\p{N}']+`)

// common words say nothing about which occasion somebody means.
var common = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(`a an and are at be big but by day days did do evening for from get good had has have he her his home
		house how i in is it its just last lots me more morning mum dad my new next night no not of on one or our out over party photos
		pictures she some that the their them then there they this time to today too tomorrow trip turns two up us very was we week
		weekend were what when where who will with year years you your`) {
		out[w] = true
	}
	return out
}()

func keywords(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range word.FindAllString(strings.ToLower(text), -1) {
		if !common[w] && len(w) > 2 {
			out[w] = true
		}
	}
	return out
}

func shares(a, b map[string]bool) bool {
	for w := range a {
		if w != "" && b[w] {
			return true
		}
	}
	return false
}

// ordinals leaves out first, second and third, which people say about
// anything.
var ordinals = map[int]string{
	4: "fourth", 5: "fifth", 6: "sixth", 7: "seventh", 8: "eighth", 9: "ninth", 10: "tenth", 11: "eleventh", 12: "twelfth",
	13: "thirteenth", 14: "fourteenth", 15: "fifteenth", 16: "sixteenth", 17: "seventeenth", 18: "eighteenth", 19: "nineteenth",
	20: "twentieth", 30: "thirtieth",
}

func suffix(day int) string {
	if day/10 != 1 {
		switch day % 10 {
		case 1:
			return "st"
		case 2:
			return "nd"
		case 3:
			return "rd"
		}
	}
	return "th"
}

// pick chooses at most n photos: those somebody wrote a caption for first,
// then an even spread, so a burst of one moment does not crowd out the rest.
func pick(photos []*item, n int) []*item {
	if len(photos) <= n {
		return photos
	}
	chosen := map[*item]bool{}
	spread := func(from []*item, want int) {
		for k := range min(want, len(from)) {
			chosen[from[k*len(from)/min(want, len(from))]] = true
		}
	}
	var told, quiet []*item
	for _, p := range photos {
		if p.text != "" {
			told = append(told, p)
		} else {
			quiet = append(quiet, p)
		}
	}
	spread(told, n)
	spread(quiet, n-len(chosen))
	var out []*item
	for _, p := range photos {
		if chosen[p] {
			out = append(out, p)
		}
	}
	return out
}
