package engine

import (
	"context"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
)

// RuntimePermissions belongs to one live provider connection. Cancel its
// context on disconnect. Never replay stored answers into a new session.
type RuntimePermissions struct {
	live     context.Context
	store    *storage.Store
	key      executor.AttemptKey
	provider string
}

func NewRuntimePermissions(live context.Context, store *storage.Store, key executor.AttemptKey, provider string) *RuntimePermissions {
	return &RuntimePermissions{live, store, key, provider}
}

type PermissionRequest struct {
	storage.Permission
	session  *RuntimePermissions
	original storage.Permission // Immutable copy bound to this connection.
}

func (r *RuntimePermissions) Open(requestID string, expires time.Time) (PermissionRequest, error) {
	p, err := r.store.OpenPermission(r.live, r.key, r.provider, requestID, expires)
	if err != nil {
		return PermissionRequest{}, err
	}
	return PermissionRequest{Permission: p, session: r, original: p}, nil
}

func (r *RuntimePermissions) owns(p PermissionRequest) bool {
	return r != nil && p.session == r && p.Permission == p.original &&
		p.Key == r.key && p.Provider == r.provider && r.live.Err() == nil
}

// Answer authorizes only a reply to this request on the original connection.
// A provider withdrawal must call Close before accepting another response.
func (r *RuntimePermissions) Answer(p PermissionRequest, allow bool) error {
	if !r.owns(p) {
		return storage.ErrStale
	}
	return r.store.AnswerPermission(r.live, p.original, allow)
}

func (r *RuntimePermissions) Close(p PermissionRequest) error {
	if !r.owns(p) {
		return storage.ErrStale
	}
	return r.store.ClosePermission(r.live, p.original)
}
