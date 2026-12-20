//go:build !darwin

package storage

import (
	"errors"
	"os"
)

var ErrStoreShared = errors.New("store is currently open in another live instance")

func acquireStoreLock(string) (*os.File, error) { return nil, nil }
func releaseStoreLock(*os.File) error           { return nil }

func (s *Store) WithExclusiveStore(func() error) error {
	return ErrStoreShared
}
