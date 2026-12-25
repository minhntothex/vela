package app

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
)

func TestProjectLogo(t *testing.T) {
	const (
		png  = "\x89PNG\r\n\x1a\nimage"
		jpeg = "\xff\xd8\xffimage"
		ico  = "\x00\x00\x01\x00image"
		webp = "RIFF\x00\x00\x00\x00WEBPVP8 image"
		svg  = `<?xml version="1.0"?><!-- mark --><svg xmlns="http://www.w3.org/2000/svg"/>`
	)
	address := func(mime, content string) string {
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString([]byte(content))
	}
	outside := filepath.Join(t.TempDir(), "outside")
	check(t, os.MkdirAll(outside, 0700))
	check(t, os.WriteFile(filepath.Join(outside, "logo.png"), []byte(png), 0600))
	m := open(t, filepath.Join(t.TempDir(), "logo.db"))
	ctx := t.Context()
	largest := png + strings.Repeat("x", maxLogoBytes-len(png))

	for _, tc := range []struct {
		name  string
		files map[string]string
		links map[string]string // name to target
		want  string
	}{
		{name: "none"},
		{name: "png", files: map[string]string{"logo.png": png}, want: address("image/png", png)},
		{name: "jpg", files: map[string]string{"logo.jpg": jpeg}, want: address("image/jpeg", jpeg)},
		{name: "jpeg", files: map[string]string{"logo.jpeg": jpeg}, want: address("image/jpeg", jpeg)},
		{name: "ico", files: map[string]string{"favicon.ico": ico}, want: address("image/x-icon", ico)},
		{name: "webp", files: map[string]string{".github/logo.webp": webp}, want: address("image/webp", webp)},
		{name: "svg", files: map[string]string{"src/assets/icon.svg": svg}, want: address("image/svg+xml", svg)},
		{name: "name before folder",
			files: map[string]string{"favicon.ico": ico, "apple-touch-icon.png": png, "docs/logo.png": png + "docs"},
			want:  address("image/png", png+"docs")},
		{name: "folders in order",
			files: map[string]string{"docs/logo.png": png + "docs", "public/logo.svg": svg},
			want:  address("image/svg+xml", svg)},
		{name: "not a listed place", files: map[string]string{"web/logo.png": png, "banner.png": png}},
		{name: "largest", files: map[string]string{"logo.png": largest}, want: address("image/png", largest)},
		{name: "too large", files: map[string]string{"logo.png": largest + "x", "icon.png": png}, want: address("image/png", png)},
		{name: "wrong content", files: map[string]string{"logo.png": jpeg, "logo.ico": "text"}},
		{name: "not an svg", files: map[string]string{"logo.svg": `<html xmlns="http://www.w3.org/1999/xhtml"/>`}},
		{name: "svg without namespace", files: map[string]string{"logo.svg": `<svg/>`}},
		{name: "text before svg", files: map[string]string{"logo.svg": "x" + svg}},
		{name: "link out of the project", links: map[string]string{"logo.png": filepath.Join(outside, "logo.png")}},
		{name: "link inside the project", files: map[string]string{"real.png": png}, links: map[string]string{"logo.png": "real.png"}},
		{name: "linked folder", files: map[string]string{"real/logo.png": png}, links: map[string]string{"public": "real"}},
		{name: "linked parent folder", files: map[string]string{"real/assets/logo.png": png}, links: map[string]string{"src": "real"}},
		{name: "folder linked outside", links: map[string]string{"public": outside}},
		{name: "directory", files: map[string]string{"logo.png/inner": png}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tc.files {
				path := filepath.Join(root, name)
				check(t, os.MkdirAll(filepath.Dir(path), 0700))
				check(t, os.WriteFile(path, []byte(content), 0600))
			}
			for name, target := range tc.links {
				check(t, os.Symlink(target, filepath.Join(root, name)))
			}
			p, err := m.SaveProject(ctx, storage.Project{Name: tc.name, Root: root})
			check(t, err)
			got, err := m.ProjectLogo(ctx, p.ID)
			check(t, err)
			if got != tc.want {
				t.Fatalf("got %.80q, want %.80q", got, tc.want)
			}
		})
	}

	if got, err := m.ProjectLogo(ctx, "removed"); got != "" || err != nil {
		t.Fatal("unknown project", got, err)
	}
	// A project folder replaced by a link is not followed.
	root := filepath.Join(t.TempDir(), "root")
	check(t, os.Mkdir(root, 0700))
	p, err := m.SaveProject(ctx, storage.Project{Name: "moved", Root: root})
	check(t, err)
	check(t, os.Remove(root))
	check(t, os.Symlink(outside, root))
	if got, err := m.ProjectLogo(ctx, p.ID); got != "" || err != nil {
		t.Fatal("linked project folder", got, err)
	}
}
