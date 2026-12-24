package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"net/http"
	"os"
	"path"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/artifacts"
)

const maxLogoBytes = 256 << 10

// Looked for in this order: every folder for the first name, then the next name.
var (
	logoNames   = []string{"logo", "icon", "favicon", "apple-touch-icon"}
	logoFolders = []string{".", "public", "static", "assets", "docs", "src/assets", "app", "src/app", "build", ".github"}
	logoTypes   = []struct{ extension, mime string }{
		{".svg", "image/svg+xml"}, {".png", "image/png"}, {".ico", "image/x-icon"},
		{".jpg", "image/jpeg"}, {".jpeg", "image/jpeg"}, {".webp", "image/webp"},
	}
)

// ProjectLogo returns the logo found in the project folder as a data address,
// or an empty string. Show it only as an image source: an SVG may hold scripts.
func (m *Management) ProjectLogo(ctx context.Context, id string) (string, error) {
	project, err := m.project(ctx, id)
	if errors.Is(err, ErrProjectRemoved) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	// A folder that moved or became a link has no logo.
	if dir, err := directory(project.Root); err != nil || dir != project.Root {
		return "", nil
	}
	root, err := os.OpenRoot(project.Root)
	if err != nil {
		return "", nil
	}
	defer root.Close()
	var folders []string
	for _, folder := range logoFolders {
		// Only to skip the lookups; ReadPlainFile refuses links by itself.
		if info, err := root.Lstat(folder); err == nil && info.IsDir() {
			folders = append(folders, folder)
		}
	}
	for _, name := range logoNames {
		for _, folder := range folders {
			for _, t := range logoTypes {
				// An unusable file, whatever the reason, leaves the next one.
				data, err := artifacts.ReadPlainFile(root, path.Join(folder, name+t.extension), maxLogoBytes)
				if err == nil && isImage(data, t.mime) {
					return "data:" + t.mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
				}
			}
		}
	}
	return "", nil
}

func isImage(data []byte, mime string) bool {
	if mime != "image/svg+xml" {
		return http.DetectContentType(data) == mime
	}
	if !utf8.Valid(data) {
		return false
	}
	// The first element must be an SVG one, after any declaration or comment.
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	for {
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		switch t := token.(type) {
		case xml.StartElement:
			return t.Name.Local == "svg" && t.Name.Space == "http://www.w3.org/2000/svg"
		case xml.CharData:
			if len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		}
	}
}
