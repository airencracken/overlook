// SPDX-License-Identifier: AGPL-3.0-or-later

package familybook

import (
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
	result := Result{Pages: len(b.Pages), Omitted: b.Omitted}
	done := map[*item]string{}
	for _, f := range b.photos {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		src, tried := done[f.item]
		if !tried {
			data, err := entry(f.item.file, maxPhotoBytes)
			if err == nil {
				data, _, err = prepare(data, f.item.rotation)
			}
			if err == nil {
				src = fmt.Sprintf("photos/%04d.jpg", result.Photos+1)
				if err := out.WriteFile(src, data, 0o600); err != nil {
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
	style, err := assets.ReadFile("book.css")
	if err != nil {
		return Result{}, err
	}
	if err := out.WriteFile("book.css", style, 0o600); err != nil {
		return Result{}, err
	}
	file, err := out.Create("index.html")
	if err != nil {
		return Result{}, err
	}
	return result, errors.Join(bookPage.Execute(file, b), file.Close())
}
