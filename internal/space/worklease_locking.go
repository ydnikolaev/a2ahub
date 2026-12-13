package space

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/workreport"
)

type heldWorkLeaseLock struct {
	file *os.File
}

func (s *WorkLeaseStore) acquire(ctx context.Context, name string) (heldWorkLeaseLock, error) {
	file, err := s.openLockFile(name)
	if err != nil {
		return heldWorkLeaseLock{}, err
	}
	locked := false
	defer func() {
		if !locked {
			_ = file.Close() // reason: preserve the acquisition or context error
		}
	}()
	deadline := time.Now().Add(workLeaseLockWait)
	for {
		if err := ctx.Err(); err != nil {
			return heldWorkLeaseLock{}, err
		}
		err := tryLockWorkLeaseFile(file)
		if err == nil {
			locked = true
			return heldWorkLeaseLock{file: file}, nil
		}
		if !isWorkLeaseLockContended(err) {
			return heldWorkLeaseLock{}, fmt.Errorf("space: lock work lease: %w", err)
		}
		if !time.Now().Before(deadline) {
			return heldWorkLeaseLock{}, workreport.ErrSequenceConflict
		}
		timer := time.NewTimer(workLeasePoll)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return heldWorkLeaseLock{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func (s *WorkLeaseStore) openLockFile(name string) (*os.File, error) {
	before, statErr := s.root.Lstat(name)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("space: inspect work lease lock: %w", statErr)
	}
	if statErr == nil && !validWorkLeaseRegularFile(before) {
		return nil, fmt.Errorf("%w: work lease lock failed platform regular-file checks", workreport.ErrInvalidLease)
	}
	file, err := s.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	expected := before
	if errors.Is(err, os.ErrExist) {
		expected, err = s.root.Lstat(name)
		if err != nil {
			return nil, fmt.Errorf("space: inspect existing work lease lock: %w", err)
		}
		if !validWorkLeaseRegularFile(expected) {
			return nil, fmt.Errorf("%w: work lease lock failed platform regular-file checks", workreport.ErrInvalidLease)
		}
		file, err = s.root.OpenFile(name, os.O_RDWR, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("space: open work lease lock: %w", err)
	}
	opened, err := file.Stat()
	if err != nil {
		_ = file.Close() // reason: preserve the stat error
		return nil, fmt.Errorf("space: inspect opened work lease lock: %w", err)
	}
	after, err := s.root.Lstat(name)
	if err != nil {
		_ = file.Close() // reason: preserve the rooted re-inspection error
		return nil, fmt.Errorf("space: re-inspect work lease lock: %w", err)
	}
	if !validWorkLeaseRegularFile(opened) || !validWorkLeaseRegularFile(after) || !os.SameFile(opened, after) ||
		(expected != nil && !os.SameFile(expected, opened)) || (statErr == nil && !os.SameFile(before, opened)) {
		_ = file.Close() // reason: the invalid lock handle is never returned
		return nil, fmt.Errorf("%w: work lease lock changed while opening", workreport.ErrInvalidLease)
	}
	return file, nil
}

func (s *WorkLeaseStore) release(lock heldWorkLeaseLock) error {
	if lock.file == nil {
		return nil
	}
	unlockErr := unlockWorkLeaseFile(lock.file)
	closeErr := lock.file.Close()
	if unlockErr != nil || closeErr != nil {
		return fmt.Errorf("space: release work lease lock: %w", errors.Join(unlockErr, closeErr))
	}
	return nil
}

func (s *WorkLeaseStore) readLock(name string) ([]byte, error) {
	info, err := s.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !validWorkLeaseRegularFile(info) {
		return nil, fmt.Errorf("%w: work lease lock failed platform regular-file checks", workreport.ErrInvalidLease)
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = f.Close() // reason: reads report their primary error; the descriptor is read-only
	}()
	opened, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("space: inspect opened work lease lock: %w", err)
	}
	if !validWorkLeaseRegularFile(opened) || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%w: work lease lock changed while opening", workreport.ErrInvalidLease)
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1025))
	if err != nil {
		return nil, err
	}
	if len(raw) > 1024 {
		return nil, fmt.Errorf("%w: work lease lock payload exceeds 1024 bytes", workreport.ErrInvalidLease)
	}
	return raw, nil
}
