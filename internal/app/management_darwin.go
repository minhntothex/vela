// Package app implements Vela's management operations without a WebView.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/storage"
)

// Management is the entire bound application API. It has no executor,
// credential lookup, arbitrary file reader, or raw database methods.
type Management struct {
	db      *storage.Store
	secrets []string
}

func New(db *storage.Store, knownSecrets ...string) *Management {
	return &Management{db: db, secrets: slices.Clone(knownSecrets)}
}

// NewDesktop snapshots ambient credentials for redaction only.
func NewDesktop(db *storage.Store) *Management {
	namePattern := regexp.MustCompile(`(?i)key|token|secret|password`)
	var secrets []string
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		if len(value) >= 8 && namePattern.MatchString(name) {
			secrets = append(secrets, value)
		}
	}
	return New(db, secrets...)
}

var (
	errInvalid = errors.New("invalid or sensitive configuration")
	errStore   = errors.New("record unavailable, changed or in use")
	errPath    = errors.New("check the workspace and project-relative paths")
	envName    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)
	credential = regexp.MustCompile(`(?i)(-----BEGIN [A-Z ]*PRIVATE KEY|\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)[a-z0-9_-]{6,}|\bbearer\s+\S+|(?:api[_-]?key|password|passwd|secret|token|authorization)\s*[:=]|--(?:api-key|password|token|secret)\b|://[^/\s]+:[^/\s]+@)`)
)

// Free text is for nonsecret content only. Reject known literals and
// common embedded credentials instead of rewriting commands or prompts.
func (m *Management) public(v any) bool {
	data, err := json.Marshal(v)
	if err != nil || len(data) > 8<<20 {
		return false
	}
	var decoded any
	if json.Unmarshal(data, &decoded) != nil {
		return false
	}
	var visit func(any) bool
	visit = func(x any) bool {
		switch val := x.(type) {
		case string:
			return !strings.ContainsRune(val, 0) && !credential.MatchString(val) && (len(m.secrets) == 0 || redact.Text(val, m.secrets...) == val)
		case []any:
			for _, item := range val {
				if !visit(item) {
					return false
				}
			}
		case map[string]any:
			for k, item := range val {
				if !visit(k) || !visit(item) {
					return false
				}
			}
		}
		return true
	}
	return visit(decoded)
}

// Never return driver diagnostics, filesystem paths from errors, or failed inputs.
func result[T any](m *Management, v T, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, errStore
	}
	if !m.public(v) {
		return zero, errInvalid
	}
	return v, nil
}

func stored(err error) error {
	if err != nil {
		return errStore
	}
	return nil
}

var errExecutable = errors.New("Enter an absolute executable path or leave it blank to search PATH.")

func validExecutable(path string) bool {
	return path == "" || filepath.IsAbs(path) && !strings.ContainsAny(path, "\r\n")
}

func validName(name string) bool {
	return len(name) <= 200 && strings.TrimSpace(name) != "" && !strings.ContainsAny(name, "\r\n\x00")
}

func refs(names []string) bool {
	for _, name := range names {
		if !envName.MatchString(name) {
			return false
		}
	}
	return true
}

func directory(path string) (string, error) {
	if !filepath.IsAbs(path) || !utf8.ValidString(path) {
		return "", errPath
	}
	dir, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", errPath
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", errPath
	}
	return dir, nil
}

// workingPath is the folder a run of the project works in.
func workingPath(p storage.Project) (string, error) {
	base, err := directory(p.Root)
	if err != nil || base != p.Root || !fs.ValidPath(p.WorkingDirectory) {
		return "", errPath
	}
	dir, err := directory(filepath.Join(base, p.WorkingDirectory))
	if err != nil {
		return "", errPath
	}
	rel, err := filepath.Rel(base, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errPath
	}
	return dir, nil
}

// projectPath is workingPath with the project's context files in place.
func projectPath(p storage.Project) (string, error) {
	dir, err := workingPath(p)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", errPath
	}
	defer root.Close()
	for key, name := range p.ContextFiles {
		if !validName(key) || !fs.ValidPath(name) {
			return "", errPath
		}
		info, err := root.Stat(name)
		if err != nil || !info.Mode().IsRegular() {
			return "", errPath
		}
	}
	return dir, nil
}

func (m *Management) SaveProject(ctx context.Context, p storage.Project) (storage.Project, error) {
	if !validName(p.Name) || !refs(p.EnvironmentRefs) || !m.public(p) {
		return storage.Project{}, errInvalid
	}
	root, err := directory(p.Root)
	if err != nil {
		return storage.Project{}, err
	}
	p.Root = root
	if p.WorkingDirectory == "" {
		p.WorkingDirectory = "."
	}
	if _, err = projectPath(p); err != nil || !m.public(p) {
		return storage.Project{}, errPath
	}
	v, err := m.db.PutProject(ctx, p)
	return result(m, v, err)
}

func (m *Management) ListProjects(ctx context.Context) ([]storage.Project, error) {
	v, err := m.db.Projects(ctx)
	return result(m, v, err)
}

func (m *Management) RemoveProject(ctx context.Context, id string) error {
	return stored(m.db.RemoveProject(ctx, id))
}

func (m *Management) SelectProject(ctx context.Context, id string) error {
	return stored(m.db.SelectProject(ctx, id))
}

func (m *Management) ActiveProject(ctx context.Context) (string, error) {
	v, err := m.db.ActiveProject(ctx)
	return result(m, v, err)
}

func (m *Management) SaveProfile(ctx context.Context, p storage.Profile) (storage.Profile, error) {
	if p.Permission == "" {
		p.Permission = "read-only"
	}
	switch {
	case len(p.EnvironmentRefs) > 0:
		return storage.Profile{}, errProfileEnvironment
	case !validName(p.Name):
		return storage.Profile{}, errors.New("Enter a single-line profile name of up to 200 bytes.")
	case !m.public(p):
		return storage.Profile{}, errInvalid
	case !slices.Contains([]string{"codex", "claude"}, p.Agent):
		return storage.Profile{}, errors.New("Choose Claude Code or Codex.")
	case !validExecutable(p.Executable):
		return storage.Profile{}, errExecutable
	}
	if err := checkCapabilities(p.Agent, p); err != nil {
		return storage.Profile{}, err
	}
	if p.EditWithoutAsking && !editsUnaskedBy(p.Agent, p) {
		return storage.Profile{}, errAutoEdit
	}
	if err := adapters.ValidateOptions(p.Agent, p.Model, p.Effort); err != nil {
		return storage.Profile{}, err
	}
	if !p.MCPServers {
		p.MCPServerNames = nil
	}
	p.MCPServerNames = serverNames(p.MCPServerNames)
	v, err := m.db.PutProfile(ctx, p)
	if errors.Is(err, storage.ErrStale) {
		return storage.Profile{}, errors.New("This profile no longer exists. Reopen Agents.")
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: agent_profiles.name") {
		return storage.Profile{}, errors.New("That profile name is already in use. Choose another name.")
	}
	return result(m, v, err)
}

func (m *Management) ListProfiles(ctx context.Context) ([]storage.Profile, error) {
	v, err := m.db.Profiles(ctx)
	return result(m, v, err)
}

func (m *Management) RemoveProfile(ctx context.Context, id string) error {
	return stored(m.db.RemoveProfile(ctx, id))
}

func (m *Management) Settings(ctx context.Context) (storage.Preferences, error) {
	v, err := m.db.Preferences(ctx)
	return result(m, v, err)
}

func (m *Management) SaveSettings(ctx context.Context, p storage.Preferences) error {
	if !m.public(p) || !slices.Contains([]string{"system", "light", "dark"}, p.Theme) ||
		p.MaxConcurrentRuns < 1 || p.MaxAttempts < 1 || !validTimeout(p.TimeoutSeconds) || p.RetentionDays < 0 ||
		(p.Shell != "" && !filepath.IsAbs(p.Shell)) {
		return errInvalid
	}
	if p.DefaultWorkspace != "" {
		dir, err := directory(p.DefaultWorkspace)
		if err != nil {
			return err
		}
		p.DefaultWorkspace = dir
		if !m.public(p) {
			return errInvalid
		}
	}
	return stored(m.db.SetPreferences(ctx, p))
}
