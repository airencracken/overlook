// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed book.html book.css
var assets embed.FS

var bookPage = template.Must(template.New("book.html").ParseFS(assets, "book.html"))

// Result says what went into a book.
type Result struct {
	Pages, Photos int
	// Omitted counts photos left out so an occasion stays readable, and
	// Unreadable those in a format the book cannot print.
	Omitted, Unreadable int
}

// Write makes a book in dir, which must not exist yet. It appears whole or not
// at all.
func Write(ctx context.Context, dir string, exports []*Export, o Options) (Result, error) {
	b, err := compose(exports, o)
	if err != nil {
		return Result{}, err
	}
	if _, err := os.Lstat(dir); err == nil {
		return Result{}, fmt.Errorf("%s already exists; choose a new folder", dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Result{}, err
	}
	stage, err := os.MkdirTemp(filepath.Dir(filepath.Clean(dir)), ".familybook-")
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	result, err := b.write(ctx, stage)
	if err != nil {
		return Result{}, err
	}
	return result, os.Rename(stage, dir)
}

func (b *book) write(ctx context.Context, dir string) (Result, error) {
	out, err := os.OpenRoot(dir)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = out.Close() }()
	if err := out.Mkdir("photos", 0o700); err != nil {
		return Result{}, err
	}
	return b.save(ctx, printed, func(name string, data []byte) error { return out.WriteFile(name, data, 0o600) })
}

// printed reads an item's photo and makes it ready for the book.
func printed(i *item) ([]byte, error) {
	data, err := entry(i.file, maxPhotoBytes)
	if err != nil {
		return nil, err
	}
	data, _, err = prepare(data, i.rotation)
	return data, err
}

// save hands every file of the book to put, the page last.
func (b *book) save(ctx context.Context, picture func(*item) ([]byte, error), put func(name string, data []byte) error) (Result, error) {
	result := Result{Pages: len(b.Pages), Omitted: b.Omitted}
	done := map[*item]string{}
	for _, f := range b.photos {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		src, tried := done[f.item]
		if !tried {
			if data, err := picture(f.item); err == nil {
				src = fmt.Sprintf("photos/%04d.jpg", result.Photos+1)
				if err := put(src, data); err != nil {
					return Result{}, err
				}
				result.Photos++
			} else {
				result.Unreadable++
			}
			done[f.item] = src
		}
		f.Src = src
	}
	if err := put("book.css", Style()); err != nil {
		return Result{}, err
	}
	var page bytes.Buffer
	if err := bookPage.Execute(&page, b); err != nil {
		return Result{}, err
	}
	return result, put("index.html", page.Bytes())
}

// Style is the book's stylesheet.
func Style() []byte {
	style, err := assets.ReadFile("book.css")
	if err != nil {
		panic(err) // it is compiled in
	}
	return style
}
