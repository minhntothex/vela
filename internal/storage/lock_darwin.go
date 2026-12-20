package storage

import (
	"errors"
	"os"
	"syscall"
)

// ErrStoreShared reports that another live process or Store handle currently
// holds an open lock on this database.
var ErrStoreShared = errors.New("store is currently open in another live instance")

func acquireStoreLock(dbPath string) (*os.File, error) {
	f, err := os.OpenFile(dbPath+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func releaseStoreLock(f *os.File) error {
	if f == nil {
		return nil
	}
	return f.Close()
}

// WithExclusiveStore runs fn while holding an exclusive flock on the store's
// instance lock, then restores the shared lock before returning. If another
// live Store handle holds the lock, it returns ErrStoreShared without running fn.
func (s *Store) WithExclusiveStore(fn func() error) error {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	if s.lock == nil {
		return ErrStoreShared
	}
	if err := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		// BSD flock releases the held LOCK_SH when a non-blocking LOCK_EX upgrade fails;
		// restore LOCK_SH immediately so other instances still see us as live.
		_ = syscall.Flock(int(s.lock.Fd()), syscall.LOCK_SH)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrStoreShared
		}
		return err
	}
	defer func() {
		_ = syscall.Flock(int(s.lock.Fd()), syscall.LOCK_SH)
	}()
	return fn()
}
