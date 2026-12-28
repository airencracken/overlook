// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The Folkweave widget shows the newest posts of the member's group from
// GET /api/v1/timeline. Links are rebuilt from the configured origin, and the
// first photo of a post reaches the browser only through Overlook, re-encoded,
// fetched with the member's key from Folkweave's /photos/ID?width=320.

const (
	folkweaveMaxPosts = 20
	// folkweaveExcerpt is Folkweave's longest timeline text, plus the
	// ellipsis it adds.
	folkweaveExcerpt = 280
)

var folkweavePhotoPath = regexp.MustCompile(`^/photos/([0-9a-f]{32})$`)

// folkweaveReply is GET /api/v1/timeline as Folkweave documents it.
type folkweaveReply struct {
	Group *struct {
		Title string `json:"title"`
	} `json:"group"`
	Posts []struct {
		ID     int64  `json:"id"`
		Kind   string `json:"kind"`
		Author struct {
			Name     string `json:"name"`
			Username string `json:"username"`
		} `json:"author"`
		Created *time.Time `json:"created_at"`
		Edited  bool       `json:"edited"`
		Text    string     `json:"text"`
		Photos  int        `json:"photos"`
		Clips   int        `json:"clips"`
		Replies int        `json:"replies"`
		Poll    bool       `json:"poll"`
		Event   *struct {
			Title  string     `json:"title"`
			Starts *time.Time `json:"starts_at"`
		} `json:"event"`
		Photo *struct {
			Alt       string `json:"alt"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			Path      string `json:"path"`
			Thumbnail string `json:"thumbnail"`
		} `json:"photo"`
		RepostOf string `json:"repost_of"`
	} `json:"posts"`
	Generated *time.Time `json:"generated_at"`
}

// folkweaveTimeline is what the widget shows.
type folkweaveTimeline struct {
	Group string          `json:"group"`
	URL   string          `json:"url"`
	Posts []folkweavePost `json:"posts"`
}

type folkweavePost struct {
	URL      string          `json:"url"`
	Kind     string          `json:"kind"`
	Author   string          `json:"author"`
	Username string          `json:"username"`
	Created  time.Time       `json:"createdAt"`
	Edited   bool            `json:"edited,omitempty"`
	Mine     bool            `json:"mine,omitempty"`
	Text     string          `json:"text"`
	Photos   int             `json:"photos"`
	Clips    int             `json:"clips"`
	Replies  int             `json:"replies"`
	Poll     bool            `json:"poll,omitempty"`
	Event    *folkweaveEvent `json:"event,omitempty"`
	Photo    *folkweavePhoto `json:"photo,omitempty"`
	RepostOf string          `json:"repostOf,omitempty"`
}

type folkweaveEvent struct {
	Title    string    `json:"title"`
	StartsAt time.Time `json:"startsAt"`
}

type folkweavePhoto struct {
	Alt    string `json:"alt"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	// Thumbnail is an Overlook address, filled in for one widget.
	Thumbnail string `json:"thumbnail"`
	id        string
}

var postLink = regexp.MustCompile(`(?i)https?://\S+`)

// shortLinks leaves only the site of each web address in text. The whole
// address of a share link is its key, and Folkweave shows the post itself.
func shortLinks(text string) string {
	return postLink.ReplaceAllStringFunc(text, func(raw string) string {
		address := strings.TrimRight(raw, ".,;:!?)]}>'\"…")
		u, err := url.Parse(address)
		if err != nil || u.Hostname() == "" {
			return "link"
		}
		return u.Hostname() + raw[len(address):]
	})
}

func folkweaveCount(n int) bool { return n >= 0 && n <= 1_000_000 }

// timeline reads up to limit posts with the member's key.
func (c *hubClient) timeline(ctx context.Context, key string, limit int) (folkweaveTimeline, error) {
	return hubRead(ctx, c, key, "timeline\n"+strconv.Itoa(limit), func(ctx context.Context) (folkweaveTimeline, error) {
		address := c.base.JoinPath("api", "v1", "timeline")
		address.RawQuery = url.Values{"limit": {strconv.Itoa(limit)}}.Encode()
		var reply folkweaveReply
		if err := c.getJSON(ctx, key, address, &reply); err != nil {
			return folkweaveTimeline{}, err
		}
		return c.checkTimeline(reply, limit)
	})
}

// checkTimeline accepts only the documented shape, within its limits, and
// keeps no address from the reply: links are rebuilt from the configured
// origin.
func (c *hubClient) checkTimeline(reply folkweaveReply, limit int) (folkweaveTimeline, error) {
	if reply.Group == nil || !textOK(reply.Group.Title, 200, false, false) || reply.Posts == nil ||
		len(reply.Posts) > limit || reply.Generated == nil {
		return folkweaveTimeline{}, errHubReply
	}
	timeline := folkweaveTimeline{Group: reply.Group.Title, URL: c.base.JoinPath("/").String(), Posts: make([]folkweavePost, 0, len(reply.Posts))}
	seen := map[int64]bool{}
	for _, raw := range reply.Posts {
		if raw.ID < 1 || seen[raw.ID] || (raw.Kind != "post" && raw.Kind != "repost") || raw.Created == nil ||
			!textOK(raw.Author.Name, 100, true, false) || !textOK(raw.Author.Username, 64, false, false) ||
			!textOK(raw.Text, folkweaveExcerpt, true, false) || !textOK(raw.RepostOf, 100, true, false) ||
			(raw.RepostOf != "" && raw.Kind != "repost") ||
			!folkweaveCount(raw.Photos) || !folkweaveCount(raw.Clips) || !folkweaveCount(raw.Replies) {
			return folkweaveTimeline{}, errHubReply
		}
		seen[raw.ID] = true
		post := folkweavePost{
			URL: c.base.JoinPath("posts", strconv.FormatInt(raw.ID, 10)).String(), Kind: raw.Kind,
			Author: raw.Author.Name, Username: raw.Author.Username, Created: raw.Created.UTC(), Edited: raw.Edited,
			Text: shortLinks(raw.Text), Photos: raw.Photos, Clips: raw.Clips, Replies: raw.Replies, Poll: raw.Poll, RepostOf: raw.RepostOf,
		}
		if post.Author == "" {
			post.Author = post.Username
		}
		if raw.Event != nil {
			if !textOK(raw.Event.Title, 200, false, false) || raw.Event.Starts == nil {
				return folkweaveTimeline{}, errHubReply
			}
			post.Event = &folkweaveEvent{Title: raw.Event.Title, StartsAt: raw.Event.Starts.UTC()}
		}
		if raw.Photo != nil {
			match := folkweavePhotoPath.FindStringSubmatch(raw.Photo.Path)
			if match == nil || raw.Photo.Thumbnail != raw.Photo.Path+"?width=320" || !textOK(raw.Photo.Alt, 1000, true, false) ||
				raw.Photo.Width < 1 || raw.Photo.Height < 1 || raw.Photo.Width > 100_000 || raw.Photo.Height > 100_000 || raw.Photos < 1 {
				return folkweaveTimeline{}, errHubReply
			}
			post.Photo = &folkweavePhoto{Alt: raw.Photo.Alt, Width: raw.Photo.Width, Height: raw.Photo.Height, id: match[1]}
		}
		timeline.Posts = append(timeline.Posts, post)
	}
	return timeline, nil
}

// forWidget points photo thumbnails at the widget's own Overlook route, and
// returns a copy so the cached timeline stays unchanged.
func (t folkweaveTimeline) forWidget(id string) folkweaveTimeline {
	posts := make([]folkweavePost, len(t.Posts))
	for i, post := range t.Posts {
		if post.Photo != nil {
			photo := *post.Photo
			photo.Thumbnail = "/api/folkweave/" + url.PathEscape(id) + "/photos/" + strconv.Itoa(i)
			post.Photo = &photo
		}
		posts[i] = post
	}
	t.Posts = posts
	return t
}

// photo returns one post's thumbnail, re-encoded, read with the member's key.
func (c *hubClient) photo(ctx context.Context, key, id string) (imvaultTile, error) {
	cacheKey := keyID(key) + "\n" + id
	return joinFetch(ctx, &c.reads, "photo\n"+cacheKey, func(ctx context.Context) (imvaultTile, error) {
		if tile, ok := c.tiles.get(cacheKey); ok {
			return tile, nil
		}
		tile, err := c.fetchPhoto(ctx, key, id)
		if err == nil {
			c.tiles.put(cacheKey, tile)
		}
		return tile, err
	})
}

func (c *hubClient) fetchPhoto(ctx context.Context, key, id string) (imvaultTile, error) {
	if !folkweavePhotoPath.MatchString("/photos/" + id) {
		return imvaultTile{}, errHubReply
	}
	address := c.base.JoinPath("photos", id)
	address.RawQuery = "width=320"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return imvaultTile{}, err
	}
	req.Header.Set("Accept", "image/jpeg")
	req.Header.Set("User-Agent", "Overlook")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := c.client.Do(req)
	if err != nil {
		return imvaultTile{}, errHubUnavailable
	}
	defer func() { _ = response.Body.Close() }()
	if err := hubStatus(response.StatusCode); err != nil {
		// Folkweave answers 404 for a photo asked for with a bad key.
		if errors.Is(err, errHubMissing) {
			return imvaultTile{}, errHubRejected
		}
		return imvaultTile{}, err
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "image/jpeg" || response.ContentLength > imvaultMaxTileBytes {
		return imvaultTile{}, errHubReply
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, imvaultMaxTileBytes+1))
	if err != nil || len(raw) > imvaultMaxTileBytes {
		return imvaultTile{}, errHubReply
	}
	tile, err := reencodeTile(raw, media)
	if errors.Is(err, errImvaultReply) {
		return imvaultTile{}, errHubReply
	}
	return tile, err
}

// folkweaveLines describes a timeline for curl, SSH, and the command line:
// authors, text, counts, and links, never images.
func folkweaveLines(t folkweaveTimeline) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", terminalText(t.Group, false))
	if len(t.Posts) == 0 {
		b.WriteString("No posts yet.\n")
	}
	for _, post := range t.Posts {
		author := terminalText(post.Author, false)
		if post.RepostOf != "" {
			author += " reposted " + terminalText(post.RepostOf, false)
		}
		text := terminalText(post.Text, false)
		if text == "" {
			text = "(no text)"
		}
		fmt.Fprintf(&b, "- %s: %s\n", author, text)
		var details []string
		if post.Event != nil {
			details = append(details, "Event: "+terminalText(post.Event.Title, false)+", "+post.Event.StartsAt.Format("2006-01-02 15:04 UTC"))
		}
		details = append(details, folkweaveCounts(post)...)
		details = append(details, post.Created.Format("2006-01-02 15:04 UTC"))
		fmt.Fprintf(&b, "  %s\n  %s\n", strings.Join(details, " · "), terminalText(post.URL, false))
	}
	b.WriteString(terminalText(t.URL, false))
	return b.String()
}

func folkweaveCounts(post folkweavePost) []string {
	var counts []string
	for _, count := range []struct {
		n           int
		one, plural string
	}{{post.Photos, "photo", "photos"}, {post.Clips, "clip", "clips"}, {post.Replies, "reply", "replies"}} {
		switch {
		case count.n == 1:
			counts = append(counts, "1 "+count.one)
		case count.n > 1:
			counts = append(counts, strconv.Itoa(count.n)+" "+count.plural)
		}
	}
	if post.Poll {
		counts = append(counts, "poll")
	}
	return counts
}
