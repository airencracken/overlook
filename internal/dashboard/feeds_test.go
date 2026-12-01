// SPDX-License-Identifier: AGPL-3.0-or-later

package dashboard

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestFeedAddress(t *testing.T) {
	for _, blocked := range []string{
		"http://localhost/", "http://server.localhost./", "http://127.0.0.1/", "https://[::1]/", "http://[::ffff:127.0.0.1]/",
		"http://10.0.0.2/", "http://169.254.169.254/", "http://100.64.0.1/", "http://192.0.2.10/", "http://240.0.0.1/",
		"http://[2001:db8::1]/", "http://[64:ff9b::a00:1]/", "http://[fc00::1]/", "https://example.com:2180/", "file:///etc/hosts",
	} {
		if _, err := feedAddress(blocked); err == nil {
			t.Errorf("accepted a nonpublic feed address: %s", blocked)
		}
	}
	for _, allowed := range []string{"https://example.net/rss.xml", "https://8.8.8.8:443/rss", "https://[2606:4700::1]/rss"} {
		if _, err := feedAddress(allowed); err != nil {
			t.Errorf("public feed %s: %v", allowed, err)
		}
	}
	redirect := newFeeds().client.CheckRedirect
	r, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	if err := redirect(r, nil); err == nil {
		t.Fatal("redirect to a nonpublic address was accepted")
	}
}

func TestParseFeed(t *testing.T) {
	base, _ := url.Parse("https://example.org/news/feed.xml")
	for _, sample := range []struct {
		name, xml string
		want      []Headline
	}{
		{"RSS", `<rss version="2.0"><channel><item><title> First    story </title><link>first</link></item><item><title>Repeated</title><link>first</link></item><item><title>Unsafe</title><link>javascript:void(0)</link></item></channel></rss>`, []Headline{{"First story", "https://example.org/news/first"}}},
		{"Atom", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>A &amp; B</title><link rel="self" href="/self"/><link rel="alternate" href="/story"/></entry></feed>`, []Headline{{"A & B", "https://example.org/story"}}},
		{"RSS 1.0", `<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><item><title>A</title><link>/a</link></item></rdf:RDF>`, []Headline{{"A", "https://example.org/a"}}},
		{"empty", `<rss><channel></channel></rss>`, []Headline{}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			got, err := parseFeed(strings.NewReader(sample.xml), base)
			if err != nil || !reflect.DeepEqual(got, sample.want) {
				t.Fatalf("got %#v (%v), want %#v", got, err, sample.want)
			}
		})
	}
	for _, bad := range []string{`<html></html>`, `<feed>`, strings.Repeat("a", (1<<20)+1)} {
		if _, err := parseFeed(strings.NewReader(bad), base); err == nil {
			t.Fatal("invalid or oversized feed was accepted")
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestFeedCache(t *testing.T) {
	f := newFeeds()
	calls := 0
	f.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusOK, Request: r,
			Body: io.NopCloser(strings.NewReader("<rss><channel><item><title>A</title><link>/a</link></item></channel></rss>")),
		}, nil
	})
	for range 2 {
		got := f.read(context.Background(), "https://example.org/rss")
		if got.Error != "" || len(got.Headlines) != 1 || got.Headlines[0].URL != "https://example.org/a" {
			t.Fatalf("unexpected fetched feed: %#v", got)
		}
	}
	if calls != 1 {
		t.Fatalf("made %d publisher requests, want 1", calls)
	}
}
