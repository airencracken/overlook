// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"slices"
	"sync"
)

// The year corner is one small section at the end of the paper: a photo and a
// thing or two from the same week in the latest earlier year that has any.
// Only apps that just answered for the paper are asked, with the same keys and
// the same route, one year after another until one has something.

const (
	// paperYears is how many years back the corner looks.
	paperYears = 5
	// paperBrief is the longest text in the corner.
	paperBrief = 280
)

// paperYearApps can fill the corner. Witmoot has only titles to give.
var paperYearApps = []string{"imvault", "folkweave", "songstead", "tidings"}

// yearsBefore is the same seven dates n years earlier, whatever weekday they
// were. February 29 counts as March 1 in a year without one.
func (i paperIssue) yearsBefore(n int) paperIssue {
	year, month, day := i.from().Date()
	year, month, day = startOfDay(year-n, month, day, i.Sunday.Location()).Date()
	return paperIssue{startOfDay(year, month, day+7, i.Sunday.Location())}
}

// Year names the year of the week, or both around New Year.
func (i paperIssue) Year() string {
	first, last := i.from().Format("2006"), i.day(-1).Format("2006")
	if first != last {
		return first + "–" + last[2:]
	}
	return first
}

// paperCorner is what the corner prints.
type paperCorner struct {
	Issue   paperIssue
	Photo   *paperPhoto
	Posts   []paperPost
	Songs   []paperSong
	Stories []paperStory
}

// paperYear finds the corner's year. It gives up quietly when time runs out
// or nothing is found.
func (s *Service) paperYear(ctx context.Context, set *appSet, account string, issue paperIssue, parts map[string]paperPart) *paperCorner {
	ctx, cancel := context.WithTimeout(ctx, s.searchTime/2)
	defer cancel()
	type source struct {
		client forYouClient
		key    string
	}
	sources := map[string]source{}
	for _, app := range paperYearApps {
		if parts[app].state != searchFound {
			continue
		}
		if client, key, err := set.appClient(ctx, account, app); err == nil {
			sources[app] = source{client, key}
		}
	}
	// A photo printed this week, such as an old one just added, is not repeated.
	printed := map[searchID]bool{}
	for _, item := range parts["imvault"].items {
		printed[item.ID] = true
	}
	for n := 1; n <= paperYears && len(sources) > 0 && ctx.Err() == nil; n++ {
		then := issue.yearsBefore(n)
		found := map[string]paperPart{}
		var failed []string
		var mu sync.Mutex
		var asks sync.WaitGroup
		for app, from := range sources {
			asks.Go(func() {
				state, items, _ := from.client.sharedBy(ctx, from.key, then, app == "imvault")
				mu.Lock()
				defer mu.Unlock()
				if state != searchFound {
					failed = append(failed, app)
					return
				}
				if app == "imvault" {
					items = slices.DeleteFunc(items, func(item paperItem) bool { return printed[item.ID] })
				}
				found[app] = paperPart{app: app, base: from.client.base, state: state, items: items}
			})
		}
		asks.Wait()
		for _, app := range failed {
			delete(sources, app)
		}
		if corner := pickCorner(then, found); corner != nil {
			return corner
		}
	}
	return nil
}

// pickCorner takes one photo and up to two other things, of different kinds:
// the longest post, then the newest song, then the newest story.
func pickCorner(issue paperIssue, parts map[string]paperPart) *paperCorner {
	page := paperPage{Issue: issue}
	photos, _ := page.read(parts, "January 2")
	corner := &paperCorner{Issue: issue}
	if i := slices.IndexFunc(photos, func(photo *paperPhoto) bool { return !photo.Clip }); i >= 0 {
		corner.Photo = photos[i]
	}
	best := -1
	for i, post := range page.Posts {
		withPhoto := corner.Photo == nil && post.Photo != nil
		if withPhoto || post.Headline+post.Text != "" && (best < 0 || len(post.Headline)+len(post.Text) > len(page.Posts[best].Headline)+len(page.Posts[best].Text)) {
			best = i
		}
		if withPhoto {
			// A post that brings the only photo is the one to show.
			corner.Photo = post.Photo
			break
		}
	}
	room := 2
	if best >= 0 {
		post := page.Posts[best]
		post.Text = paperText(post.Text, paperBrief)
		if post.Headline+post.Text != "" {
			corner.Posts = []paperPost{post}
			room--
		}
	}
	if len(page.Songs) > 0 {
		song := page.Songs[0]
		song.Note = paperText(song.Note, paperBrief)
		corner.Songs = []paperSong{song}
		room--
	}
	if len(page.Stories) > 0 && room > 0 {
		story := page.Stories[0]
		story.Note, story.Excerpt = paperText(story.Note, paperBrief), paperText(story.Excerpt, paperBrief)
		if story.Note != "" {
			story.Excerpt = ""
		}
		corner.Stories = []paperStory{story}
	}
	if corner.Photo == nil && len(corner.Posts)+len(corner.Songs)+len(corner.Stories) == 0 {
		return nil
	}
	return corner
}
