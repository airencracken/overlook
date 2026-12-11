// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/overlook/internal/dashboard"
	"golang.org/x/term"
)

func terminalToken(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: overlook terminal-token")
	}
	value, digest := token.New()
	if _, err := fmt.Fprintln(os.Stderr, "Token digest for the access file", digest); err != nil {
		return err
	}
	_, err := fmt.Fprintln(os.Stdout, value)
	return err
}

func renderOnce(args []string, stdout io.Writer, stderr io.Writer) error {
	flags := flag.NewFlagSet("overlook once", flag.ContinueOnError)
	flags.SetOutput(stderr)
	base := flags.String("url", option("OVERLOOK_URL", "http://127.0.0.1:8086"), "URL of a running Overlook instance")
	list := flags.Bool("list", false, "list page and widget IDs without fetching their contents")
	page := flags.String("page", "", "dashboard page ID")
	widget := flags.String("widget", "", "widget instance ID")
	format := flags.String("format", "", "text, ansi, or json")
	width := flags.Int("width", 0, "output width from 20 to 240")
	tokenFile := flags.String("token-file", option("OVERLOOK_TOKEN_FILE", ""), "private file with a terminal access token")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *list && (*page != "" || *widget != "") {
		return errors.New("use --list on its own, without --page or --widget")
	}
	if flags.NArg() != 0 || *page != "" && *widget != "" {
		return errors.New("choose at most one page or widget ID")
	}
	if *width != 0 && (*width < 20 || *width > 240) {
		return errors.New("choose a width between 20 and 240")
	}
	var terminal bool
	if file, ok := stdout.(*os.File); ok {
		fd := int(file.Fd())
		terminal = term.IsTerminal(fd)
		if *width == 0 && terminal {
			*width, _, _ = term.GetSize(fd)
		}
	}
	if *format == "" {
		*format = "text"
		if terminal && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
			*format = "ansi"
		}
	}
	if *width == 0 {
		*width = 80
	}
	*width = min(240, max(20, *width))
	target, err := onceURL(*base, *page, *widget, *format, *width)
	if err != nil {
		return err
	}
	if *list {
		target = target.JoinPath("index")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return errors.New("invalid Overlook request")
	}
	if *tokenFile != "" {
		value, err := dashboard.ReadTerminalToken(*tokenFile)
		if err != nil {
			return fmt.Errorf("read terminal token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+value)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request Overlook: %w", err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return errors.New("Overlook returned 401. Check --token-file or create a token in Settings under Terminal access")
	case http.StatusNotFound:
		if *page != "" || *widget != "" {
			return errors.New("Overlook returned 404. Run overlook once --list to find page and widget IDs")
		}
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Overlook returned %d %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	content := response.Header.Get("Content-Type")
	if *format == "json" && content != "application/json" || *format != "json" && !strings.HasPrefix(content, "text/plain") {
		return errors.New("Overlook returned an unexpected content type")
	}
	const maxOutput = 2 << 20
	contents, err := io.ReadAll(io.LimitReader(response.Body, maxOutput+1))
	if err != nil {
		return err
	}
	if len(contents) > maxOutput {
		return errors.New("Overlook output exceeds its size limit")
	}
	_, err = stdout.Write(contents)
	return err
}

func onceURL(base, page, widget, format string, width int) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Scheme != "https" && (u.Scheme != "http" || !dashboard.Loopback(u.Host))) {
		return nil, errors.New("use an HTTPS Overlook URL or HTTP on loopback")
	}
	if format != "text" && format != "ansi" && format != "json" {
		return nil, errors.New("choose text, ansi, or json")
	}
	for _, id := range []string{page, widget} {
		if id != "" && !dashboard.ValidDashboardID(id) {
			return nil, errors.New("invalid page or widget ID")
		}
	}
	u = u.JoinPath("terminal")
	switch {
	case page != "":
		u = u.JoinPath("pages", page)
	case widget != "":
		u = u.JoinPath("widgets", widget)
	}
	u.RawQuery = url.Values{"format": {format}, "width": {strconv.Itoa(width)}}.Encode()
	return u, nil
}
