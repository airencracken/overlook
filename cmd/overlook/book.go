// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/airencracken/overlook/internal/familybook"
)

// makeBook joins members' own account exports into a book of one year.
func makeBook(args []string, stdout, stderr io.Writer) (err error) {
	flags := flag.NewFlagSet("overlook book", flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := flags.String("out", "", "new folder for the book")
	title := flags.String("title", "Our year", "title on the cover")
	year := flags.Int("year", time.Now().Year(), "year to gather")
	zone := flags.String("timezone", "Local", "time zone for dates, such as America/Los_Angeles")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: overlook book --out FOLDER [flags] EXPORT...\nEach EXPORT is an account export a member downloaded from Imvault, Folkweave, Witmoot or Songstead.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *out == "" || flags.NArg() == 0 {
		return errors.New("choose a new folder with --out and give at least one export")
	}
	location, err := time.LoadLocation(*zone)
	if err != nil {
		return fmt.Errorf("unknown time zone %q", *zone)
	}
	var exports []*familybook.Export
	for _, name := range flags.Args() {
		file, err := os.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		export, err := familybook.Read(file, info.Size(), location)
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
		if _, err := fmt.Fprintf(stdout, "%s from %s: left out %d private, deleted or other people's\n", export.App, export.Name, export.Private); err != nil {
			return err
		}
		exports = append(exports, export)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	made, err := familybook.Write(ctx, *out, exports, familybook.Options{Title: *title, Year: *year, Zone: location})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Made %d pages with %d photos. Left out %d similar photos and %d it could not read.\nOpen %s in a browser. Print it from there to get a PDF.\n",
		made.Pages, made.Photos, made.Omitted, made.Unreadable, filepath.Join(*out, "index.html"))
	return err
}
