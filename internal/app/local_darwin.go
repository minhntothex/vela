package app

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/storage"
)

// Local owns one short-lived cleanup preview per desktop session.
type Local struct {
	m        *Management
	confirm  Confirm
	mu       sync.Mutex
	token    string
	deadline time.Time
	plan     storage.CleanupPlan
}

// Confirm asks the user, outside the page, before an executable runs: to check
// the agent, or with names to read the MCP server names of its configuration.
type Confirm func(ctx context.Context, agent, path string, names bool) bool

func NewLocal(m *Management, confirm Confirm) *Local {
	return &Local{m: m, confirm: confirm}
}

func (l *Local) SetTheme(ctx context.Context, theme string) error {
	switch theme {
	case "system", "dark", "light":
		return stored(l.m.db.SetTheme(ctx, theme))
	}
	return errInvalid
}

func (l *Local) StorageUsage(ctx context.Context) (storage.Usage, error) {
	v, err := l.m.db.Usage(ctx)
	return result(l.m, v, err)
}

type CleanupPreview struct {
	Token         string `json:"token"`
	RetentionDays int    `json:"retentionDays"`
	Versions      int    `json:"versions"`
	Bytes         int64  `json:"bytes"`
}

func (l *Local) PreviewCleanup(ctx context.Context) (CleanupPreview, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.token = ""
	p, err := l.m.db.Cleanup(ctx, nil)
	if err != nil {
		return CleanupPreview{}, errStore
	}
	if p.Count > 0 {
		l.plan = p
		l.token = rand.Text()
		l.deadline = time.Now().Add(5 * time.Minute)
	}
	return CleanupPreview{Token: l.token, RetentionDays: p.Days, Versions: p.Count, Bytes: p.Bytes}, nil
}

func (l *Local) ConfirmCleanup(ctx context.Context, token string, confirmed bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if token == "" || token != l.token {
		return errInvalid
	}
	l.token = ""
	if !confirmed || !time.Now().Before(l.deadline) {
		return errInvalid
	}
	_, err := l.m.db.Cleanup(ctx, &l.plan)
	return stored(err)
}

// Read a conventional Git HEAD only. No Git command or project hooks run.
func (l *Local) ProjectBranch(ctx context.Context, id string) string {
	p, err := l.m.db.Project(ctx, id)
	if err != nil {
		return ""
	}
	dir, err := directory(p.Root)
	if err != nil || dir != p.Root {
		return ""
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	info, err := root.Lstat(".git/HEAD")
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024 {
		return ""
	}
	f, err := root.OpenFile(".git/HEAD", os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	name, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "ref: refs/heads/")
	if err != nil || !ok || !validName(name) || !l.m.public(name) {
		return ""
	}
	return name
}

type Detection struct {
	ProfileIDs     []string `json:"profileIds"`
	Path           string   `json:"path"`
	Version        string   `json:"version"`
	Authentication string   `json:"authentication"`
	Interrupt      string   `json:"interrupt"`
	Permissions    string   `json:"permissions"`
	Questions      string   `json:"questions"`
}

func availability(value executor.Availability) string {
	switch value {
	case executor.Available:
		return "Available"
	case executor.Unavailable:
		return "Unavailable"
	default:
		return "Unknown"
	}
}

var release = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func (l *Local) profilePath(p storage.Profile) (string, error) {
	name := p.Executable
	if name == "" {
		name = p.Agent
	}
	path, err := process.Resolve(name)
	if err != nil {
		return "", errPath
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil || !l.m.public(path) || strings.ContainsAny(path, "\r\n") {
		return "", errPath
	}
	return path, nil
}

// confirmed resolves the executable of p, asks before anything runs it, and
// requires the same file after the answer. names says what the run is for.
func (l *Local) confirmed(ctx context.Context, p storage.Profile, names bool) (string, error) {
	path, err := l.profilePath(p)
	if err != nil {
		return "", err
	}
	before, err := os.Stat(path)
	if err != nil || !before.Mode().IsRegular() {
		return "", errPath
	}
	if l.confirm == nil || !l.confirm(ctx, p.Agent, path, names) {
		return "", errors.New("check cancelled")
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || before.ModTime() != after.ModTime() {
		return "", errPath
	}
	return path, nil
}

// ServerList holds server names only: no command, address, argument or variable
// of a server leaves the backend.
type ServerList struct {
	Names []string `json:"names"`
	// Unreadable names the projects whose .mcp.json Vela cannot use.
	Unreadable []string `json:"unreadable"`
}

// MCPServerNames lists the servers a profile can choose from. Claude Code's come
// from the .mcp.json of every added project and nothing runs. Codex's come from
// its configuration, which takes running the executable, so Vela asks first.
func (l *Local) MCPServerNames(ctx context.Context, agent, executable string) (ServerList, error) {
	list := ServerList{Names: []string{}, Unreadable: []string{}}
	var found []string
	switch agent {
	case "claude":
		projects, err := l.m.ListProjects(ctx)
		if err != nil {
			return ServerList{}, err
		}
		for _, p := range projects {
			dir, err := workingPath(p)
			var names []string
			if err == nil {
				names, err = claude.ProjectServers(dir)
			}
			if err != nil {
				list.Unreadable = append(list.Unreadable, p.Name)
				continue
			}
			found = append(found, names...)
		}
	case "codex":
		names, err := l.codexServerNames(ctx, executable)
		if err != nil {
			return ServerList{}, err
		}
		found = names
	default:
		return ServerList{}, errInvalid
	}
	// A name that a profile could not save is not offered.
	for _, name := range serverNames(found) {
		if validServerName(name) && l.m.public(name) {
			list.Names = append(list.Names, name)
		}
	}
	return result(l.m, list, nil)
}

func (l *Local) codexServerNames(ctx context.Context, executable string) ([]string, error) {
	if !validExecutable(executable) {
		return nil, errExecutable
	}
	path, err := l.confirmed(ctx, storage.Profile{Agent: "codex", Executable: executable}, true)
	if err != nil {
		return nil, err
	}
	t, err := codex.NewProcessTransport(path)
	if err != nil {
		return nil, errPath
	}
	// An empty folder, so that no project's settings are read.
	dir, err := os.MkdirTemp("", "vela-codex-*")
	if err != nil {
		return nil, errServerNames
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	names, err := codex.Adapter{Transport: t}.ServerNames(ctx, dir)
	if errors.Is(err, executor.ErrCleanup) {
		return nil, executor.ErrCleanup
	}
	if err != nil {
		return nil, errServerNames
	}
	return names, nil
}

// DetectProfile accepts only a saved identity. Pin the resolved executable
// shown in the native confirmation and use only adapter discovery arguments.
func (l *Local) DetectProfile(ctx context.Context, id string) (Detection, error) {
	profiles, err := l.m.ListProfiles(ctx)
	if err != nil {
		return Detection{}, err
	}
	var p storage.Profile
	for _, profile := range profiles {
		if profile.ID == id {
			p = profile
			break
		}
	}
	if p.Agent != "claude" && p.Agent != "codex" {
		return Detection{}, errInvalid
	}
	path, err := l.confirmed(ctx, p, false)
	if err != nil {
		return Detection{}, err
	}
	var adapter executor.Adapter
	if p.Agent == "claude" {
		t, err := claude.NewProcessTransport(path)
		if err != nil {
			return Detection{}, errPath
		}
		adapter = claude.Adapter{Transport: t}
	} else {
		t, err := codex.NewProcessTransport(path)
		if err != nil {
			return Detection{}, errPath
		}
		adapter = codex.Adapter{Transport: t}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	caps, err := adapter.Detect(ctx)
	if err != nil {
		return Detection{}, errors.New("agent check failed")
	}
	version := caps.Version
	if !release.MatchString(version) {
		version = "Unknown"
	}
	ids := []string{p.ID}
	for _, other := range profiles {
		if other.ID == p.ID || other.Agent != p.Agent {
			continue
		}
		if resolved, err := l.profilePath(other); err == nil && resolved == path {
			ids = append(ids, other.ID)
		}
	}
	return result(l.m, Detection{ProfileIDs: ids, Path: path, Version: version, Authentication: availability(caps.Authentication), Interrupt: availability(caps.Interrupt), Permissions: availability(caps.Permissions), Questions: availability(caps.Questions)}, nil)
}
