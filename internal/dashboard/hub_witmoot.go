// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The Witmoot widget shows the member's unread replies and mentions from
// GET /api/v1/unread. Witmoot never sends what posts say, only titles, board
// names, authors, counts, and links, and Overlook keeps it that way. Links are
// rebuilt from the configured origin: only the conversation, page, and post
// numbers come from the reply.

// witmootPageSize is how many replies and mentions Witmoot lists on a page.
const witmootPageSize = 20

var witmootPostFragment = regexp.MustCompile(`^post-([1-9][0-9]{0,17})$`)

// witmootReply is GET /api/v1/unread as Witmoot documents it.
type witmootReply struct {
	Page     *int `json:"page"`
	NextPage *int `json:"next_page"`
	Counts   *struct {
		Conversations *int `json:"conversations"`
		Replies       *int `json:"replies"`
		Mentions      *int `json:"mentions"`
	} `json:"counts"`
	Replies []struct {
		ConversationID int64  `json:"conversation_id"`
		Title          string `json:"title"`
		BoardID        int64  `json:"board_id"`
		Board          string `json:"board"`
		Unread         int    `json:"unread"`
		URL            string `json:"url"`
	} `json:"replies"`
	Mentions []struct {
		PostID         int64  `json:"post_id"`
		ConversationID int64  `json:"conversation_id"`
		Title          string `json:"title"`
		BoardID        int64  `json:"board_id"`
		Board          string `json:"board"`
		Author         string `json:"author"`
		CreatedAt      string `json:"created_at"`
		URL            string `json:"url"`
	} `json:"mentions"`
}

// witmootUnread is what the widget shows.
type witmootUnread struct {
	Conversations int              `json:"conversations"`
	Replies       int              `json:"replies"`
	Mentions      int              `json:"mentions"`
	UnreadURL     string           `json:"unreadUrl"`
	MentionsURL   string           `json:"mentionsUrl"`
	Threads       []witmootThread  `json:"threads"`
	Mentioned     []witmootMention `json:"mentioned"`
}

type witmootThread struct {
	Title  string `json:"title"`
	Board  string `json:"board"`
	Unread int    `json:"unread"`
	URL    string `json:"url"`
}

type witmootMention struct {
	Title     string    `json:"title"`
	Board     string    `json:"board"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"createdAt"`
	URL       string    `json:"url"`
}

func witmootCount(n *int) bool { return n != nil && *n >= 0 && *n <= 10_000_000 }

// unread reads the first page with the member's key.
func (c *hubClient) unread(ctx context.Context, key string) (witmootUnread, error) {
	return hubRead(ctx, c, key, "unread", func(ctx context.Context) (witmootUnread, error) {
		address := c.base.JoinPath("api", "v1", "unread")
		address.RawQuery = url.Values{"page": {"1"}}.Encode()
		var reply witmootReply
		if err := c.getJSON(ctx, key, address, &reply); err != nil {
			return witmootUnread{}, err
		}
		return c.checkUnread(reply)
	})
}

// witmootLink rebuilds a conversation link on the configured origin. The
// reply's link must end in /topics/{conversation}, may carry only a page
// number, and must point at a post: at post when it is not zero.
func (c *hubClient) witmootLink(raw string, conversation, post int64) (string, bool) {
	link, err := webURL(raw)
	if err != nil || conversation < 1 || !strings.HasSuffix(link.Path, "/topics/"+strconv.FormatInt(conversation, 10)) ||
		link.RawPath != "" || link.User != nil {
		return "", false
	}
	match := witmootPostFragment.FindStringSubmatch(link.Fragment)
	if match == nil || (post != 0 && match[1] != strconv.FormatInt(post, 10)) {
		return "", false
	}
	query, err := url.ParseQuery(link.RawQuery)
	rebuilt := c.base.JoinPath("topics", strconv.FormatInt(conversation, 10))
	switch {
	case err != nil || len(query) > 1 || (len(query) == 1 && len(query["page"]) != 1):
		return "", false
	case len(query) == 1:
		page, err := strconv.Atoi(query.Get("page"))
		if err != nil || page < 1 || page > 1_000_000 || strconv.Itoa(page) != query.Get("page") {
			return "", false
		}
		rebuilt.RawQuery = "page=" + strconv.Itoa(page)
	}
	rebuilt.Fragment = match[0]
	return rebuilt.String(), true
}

// checkUnread accepts only the documented shape for the first page. A
// conversation or mention Overlook cannot show is left out on its own; a
// repeated one keeps its first appearance.
func (c *hubClient) checkUnread(reply witmootReply) (witmootUnread, error) {
	if reply.Page == nil || *reply.Page != 1 || (reply.NextPage != nil && *reply.NextPage != 2) || reply.Counts == nil ||
		!witmootCount(reply.Counts.Conversations) || !witmootCount(reply.Counts.Replies) || !witmootCount(reply.Counts.Mentions) ||
		reply.Replies == nil || reply.Mentions == nil || len(reply.Replies) > witmootPageSize || len(reply.Mentions) > witmootPageSize {
		return witmootUnread{}, errHubReply
	}
	unread := witmootUnread{
		Conversations: *reply.Counts.Conversations, Replies: *reply.Counts.Replies, Mentions: *reply.Counts.Mentions,
		UnreadURL: c.base.JoinPath("recent", "unread").String(), MentionsURL: c.base.JoinPath("recent", "mentions").String(),
		Threads: make([]witmootThread, 0, len(reply.Replies)), Mentioned: make([]witmootMention, 0, len(reply.Mentions)),
	}
	seen := map[int64]bool{}
	for _, raw := range reply.Replies {
		link, ok := c.witmootLink(raw.URL, raw.ConversationID, 0)
		title, titleOK := itemText(raw.Title, 300, 300, false)
		board, boardOK := itemText(raw.Board, 200, 200, false)
		if !ok || seen[raw.ConversationID] || raw.BoardID < 1 || raw.Unread < 1 || raw.Unread > 10_000_000 ||
			!titleOK || !boardOK {
			continue // leave out this conversation; the rest still show
		}
		seen[raw.ConversationID] = true
		unread.Threads = append(unread.Threads, witmootThread{Title: title, Board: board, Unread: raw.Unread, URL: link})
	}
	seen = map[int64]bool{}
	for _, raw := range reply.Mentions {
		link, ok := c.witmootLink(raw.URL, raw.ConversationID, raw.PostID)
		created, err := time.Parse(time.RFC3339, raw.CreatedAt)
		title, titleOK := itemText(raw.Title, 300, 300, false)
		board, boardOK := itemText(raw.Board, 200, 200, false)
		author, authorOK := itemText(raw.Author, 64, 64, false)
		if !ok || err != nil || raw.PostID < 1 || seen[raw.PostID] || raw.BoardID < 1 ||
			!titleOK || !boardOK || !authorOK {
			continue // leave out this mention; the rest still show
		}
		seen[raw.PostID] = true
		unread.Mentioned = append(unread.Mentioned, witmootMention{Title: title, Board: board, Author: author,
			CreatedAt: created.UTC(), URL: link})
	}
	return unread, nil
}

// limited keeps the first limit conversations and mentions, in a copy, so
// the cached page stays whole for other widgets.
func (u witmootUnread) limited(limit int) witmootUnread {
	u.Threads = u.Threads[:min(limit, len(u.Threads)):min(limit, len(u.Threads))]
	u.Mentioned = u.Mentioned[:min(limit, len(u.Mentioned)):min(limit, len(u.Mentioned))]
	return u
}

func plainCount(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// witmootLines describes unread replies and mentions for curl, SSH, and the
// command line.
func witmootLines(u witmootUnread) string {
	var b strings.Builder
	if u.Conversations == 0 && u.Mentions == 0 {
		b.WriteString("Nothing unread in Witmoot.\n")
	} else {
		fmt.Fprintf(&b, "%s in %s · %s\n", plainCount(u.Replies, "unread reply", "unread replies"),
			plainCount(u.Conversations, "conversation", "conversations"), plainCount(u.Mentions, "mention", "mentions"))
	}
	for _, thread := range u.Threads {
		fmt.Fprintf(&b, "- %s (%s): %s\n  %s\n", terminalText(thread.Title, false), terminalText(thread.Board, false),
			plainCount(thread.Unread, "new", "new"), terminalText(thread.URL, false))
	}
	if more := u.Conversations - len(u.Threads); more > 0 {
		fmt.Fprintf(&b, "%d more %s\n", more, map[bool]string{true: "conversation", false: "conversations"}[more == 1])
	}
	if len(u.Mentioned) > 0 {
		b.WriteString("Mentions\n")
	}
	for _, mention := range u.Mentioned {
		fmt.Fprintf(&b, "- %s in %s (%s) · %s\n  %s\n", terminalText(mention.Author, false), terminalText(mention.Title, false),
			terminalText(mention.Board, false), mention.CreatedAt.Format("2006-01-02 15:04 UTC"), terminalText(mention.URL, false))
	}
	if more := u.Mentions - len(u.Mentioned); more > 0 {
		fmt.Fprintf(&b, "%d more %s\n", more, map[bool]string{true: "mention", false: "mentions"}[more == 1])
	}
	b.WriteString(terminalText(u.UnreadURL, false))
	return b.String()
}
