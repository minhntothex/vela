package storage

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// ErrStoreShared reports that another live process or Store handle currently
// holds an open lock on this database.
var ErrStoreShared = errors.New("store is currently open in another live instance")

func storeFlock(f *os.File, mode int) error {
	return retryInterrupted(func() error { return syscall.Flock(int(f.Fd()), mode) })
}

func retryInterrupted(lock func() error) error {
	for {
		err := lock()
		if err != syscall.EINTR {
			return err
		}
	}
}

func acquireStoreLock(dbPath string) (*os.File, error) {
	f, err := os.OpenFile(dbPath+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := storeFlock(f, syscall.LOCK_SH); err != nil {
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
func (s *Store) WithExclusiveStore(fn func() error) (err error) {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	if s.lock == nil {
		return os.ErrClosed
	}
	// BSD upgrades can drop LOCK_SH. Keep peers from upgrading during that gap.
	gate, err := os.OpenFile(s.lock.Name()+".upgrade", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer gate.Close()
	if err := storeFlock(gate, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrStoreShared
		}
		return err
	}
	defer func() {
		if restore := storeFlock(s.lock, syscall.LOCK_SH); restore != nil {
			if err == ErrStoreShared {
				err = nil
			}
			err = errors.Join(err, fmt.Errorf("restore shared store lock: %w", restore))
		}
	}()
	if err := storeFlock(s.lock, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return ErrStoreShared
		}
		return err
	}
	return fn()
}
