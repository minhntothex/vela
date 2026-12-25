package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/gitrepo"
	"github.com/minhntothex/vela/internal/storage"
)

// GitIdentity is the commit identity Git would use in a project's working folder.
type GitIdentity struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Found bool   `json:"found"`
}

const gitIdentityTimeout = 5 * time.Second

var (
	errIdentityEmpty   = errors.New("Enter both a name and an email.")
	errIdentityTooLong = errors.New("Shorten the name and email to 200 bytes or fewer.")
	errIdentityChars   = errors.New("Use single-line UTF-8 text without angle brackets or control characters.")
	errIdentityEmail   = errors.New("Enter an email address containing @.")
	errIdentityStale   = errors.New("This identity no longer exists. Reopen Settings.")
	errIdentityDup     = errors.New("This name and email are already in the list.")
	errGitIdentityRead = errors.New("Could not read Git's name and email.")
)

func (m *Management) ListCommitIdentities(ctx context.Context) ([]storage.CommitIdentity, error) {
	v, err := m.db.CommitIdentities(ctx)
	return result(m, v, err)
}

func (m *Management) SaveCommitIdentity(ctx context.Context, id storage.CommitIdentity) (storage.CommitIdentity, error) {
	id.Name = strings.TrimSpace(id.Name)
	id.Email = strings.TrimSpace(id.Email)
	switch {
	case id.Name == "" || id.Email == "":
		return storage.CommitIdentity{}, errIdentityEmpty
	case len(id.Name) > 200 || len(id.Email) > 200:
		return storage.CommitIdentity{}, errIdentityTooLong
	case !gitrepo.ValidIdentity(gitrepo.Identity{Name: id.Name, Email: id.Email}):
		return storage.CommitIdentity{}, errIdentityChars
	case !strings.Contains(id.Email, "@"):
		return storage.CommitIdentity{}, errIdentityEmail
	case !m.public(id):
		return storage.CommitIdentity{}, errInvalid
	}
	v, err := m.db.PutCommitIdentity(ctx, id)
	if errors.Is(err, storage.ErrStale) {
		return storage.CommitIdentity{}, errIdentityStale
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: commit_identities.name, commit_identities.email") {
		return storage.CommitIdentity{}, errIdentityDup
	}
	return result(m, v, err)
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

func (m *Management) RemoveCommitIdentity(ctx context.Context, id string) error {
	err := m.db.RemoveCommitIdentity(ctx, id)
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		names, lookupErr := m.db.CommitIdentityProjects(ctx, id)
		if lookupErr == nil && len(names) > 0 {
			msg := "Used by " + joinNames(names) + ". Choose another identity there first."
			if m.public(msg) {
				return errors.New(msg)
			}
		}
	}
	return stored(err)
}

func (m *Management) ProjectGitIdentity(ctx context.Context, projectID string) (GitIdentity, error) {
	p, err := m.db.Project(ctx, projectID)
	if err != nil {
		return GitIdentity{}, errStore
	}
	dir, err := projectPath(p)
	if err != nil {
		return GitIdentity{}, errPath
	}
	lookupCtx, cancel := context.WithTimeout(ctx, gitIdentityTimeout)
	defer cancel()
	who, found, err := gitrepo.IdentityIn(lookupCtx, dir)
	if err != nil {
		return GitIdentity{}, errGitIdentityRead
	}
	if !found {
		return GitIdentity{Found: false}, nil
	}
	return result(m, GitIdentity{Name: who.Name, Email: who.Email, Found: true}, nil)
}
