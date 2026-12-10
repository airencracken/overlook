// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// The Songstead widget shows the start of the member's listening queue from
// GET /api/v1/queue. Song links lead to the music services Songstead names,
// so each one must be a plain HTTP or HTTPS address.

const songsteadMaxItems = 20

var (
	songsteadServices = map[string]bool{"youtube": true, "spotify": true, "apple": true, "bandcamp": true,
		"soundcloud": true, "pandora": true, "other": true}
	songsteadStatuses = map[string]string{"saved": "Listen later", "revisit": "Listen again"}
)

// songsteadReply is GET /api/v1/queue as Songstead documents it.
type songsteadReply struct {
	Items []struct {
		Position    int    `json:"position"`
		Title       string `json:"title"`
		Artist      string `json:"artist"`
		Service     string `json:"service"`
		ServiceName string `json:"service_name"`
		Link        string `json:"link"`
		Status      string `json:"status"`
	} `json:"items"`
	Total  *int    `json:"total"`
	Offset *int    `json:"offset"`
	Limit  *int    `json:"limit"`
	Next   *string `json:"next"`
}

// songsteadQueue is what the widget shows.
type songsteadQueue struct {
	Total int             `json:"total"`
	URL   string          `json:"url"`
	Items []songsteadSong `json:"items"`
}

type songsteadSong struct {
	Position    int    `json:"position"`
	Title       string `json:"title"`
	Artist      string `json:"artist,omitempty"`
	Service     string `json:"service"`
	ServiceName string `json:"serviceName"`
	Link        string `json:"link"`
	Status      string `json:"status"`
	StatusName  string `json:"statusName"`
}

// queue reads the first limit songs with the member's key.
func (c *hubClient) queue(ctx context.Context, key string, limit int) (songsteadQueue, error) {
	return hubRead(ctx, c, key, "queue\n"+strconv.Itoa(limit), func(ctx context.Context) (songsteadQueue, error) {
		address := c.base.JoinPath("api", "v1", "queue")
		address.RawQuery = url.Values{"limit": {strconv.Itoa(limit)}}.Encode()
		var reply songsteadReply
		if err := c.getJSON(ctx, key, address, &reply); err != nil {
			return songsteadQueue{}, err
		}
		return c.checkQueue(reply, limit)
	})
}

// checkQueue accepts only the documented shape for the first page.
func (c *hubClient) checkQueue(reply songsteadReply, limit int) (songsteadQueue, error) {
	if reply.Items == nil || reply.Total == nil || reply.Offset == nil || reply.Limit == nil ||
		*reply.Offset != 0 || *reply.Limit != limit || len(reply.Items) > limit ||
		*reply.Total < len(reply.Items) || *reply.Total > 10_000_000 ||
		(reply.Next != nil && !strings.HasPrefix(*reply.Next, "/api/v1/queue?")) ||
		(reply.Next == nil) != (*reply.Total == len(reply.Items)) {
		return songsteadQueue{}, errHubReply
	}
	queue := songsteadQueue{Total: *reply.Total, URL: c.base.JoinPath("queue").String(), Items: make([]songsteadSong, 0, len(reply.Items))}
	for i, raw := range reply.Items {
		status, known := songsteadStatuses[raw.Status]
		link, err := webURL(raw.Link)
		if raw.Position != i+1 || !textOK(raw.Title, 300, false, false) || !textOK(raw.Artist, 300, true, false) ||
			!songsteadServices[raw.Service] || !textOK(raw.ServiceName, 100, false, false) || !known || err != nil {
			return songsteadQueue{}, errHubReply
		}
		queue.Items = append(queue.Items, songsteadSong{
			Position: raw.Position, Title: raw.Title, Artist: raw.Artist, Service: raw.Service,
			ServiceName: raw.ServiceName, Link: link.String(), Status: raw.Status, StatusName: status,
		})
	}
	return queue, nil
}

// songsteadLines describes a queue for curl, SSH, and the command line.
func songsteadLines(q songsteadQueue) string {
	var b strings.Builder
	switch q.Total {
	case 0:
		b.WriteString("Your listening queue is empty.\n")
	case 1:
		b.WriteString("1 song in your listening queue\n")
	default:
		fmt.Fprintf(&b, "%d songs in your listening queue\n", q.Total)
	}
	for _, song := range q.Items {
		title := terminalText(song.Title, false)
		if song.Artist != "" {
			title += " – " + terminalText(song.Artist, false)
		}
		fmt.Fprintf(&b, "%d. %s (%s) [%s]\n   %s\n", song.Position, title, terminalText(song.ServiceName, false), song.StatusName,
			terminalText(song.Link, false))
	}
	if more := q.Total - len(q.Items); more > 0 {
		fmt.Fprintf(&b, "%d more in Songstead\n", more)
	}
	b.WriteString(terminalText(q.URL, false))
	return b.String()
}
