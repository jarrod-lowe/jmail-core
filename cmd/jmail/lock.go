package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lock keeps other jmail commands away from the login of an environment, until unlock is called. Cognito gives a new
// refresh token each time one is used, so two commands at once could save the wrong one, or use one that is spent.
//
// The computer drops the lock if the command dies. The file stays, as deleting it would let two commands lock two
// files of the same name.
func (o outside) lock(ctx context.Context, env string) (unlock func(), err error) {
	dir, err := o.configDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "jmail", env+".lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // our own folder, and env has only safe letters
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // as above
	if err != nil {
		return nil, err
	}
	if err := o.waitForLock(ctx, file, env); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() { _ = file.Close() }, nil // this drops the lock
}

// waitForLock asks again and again, as a call that waits for the lock itself can't be stopped.
func (o outside) waitForLock(ctx context.Context, file *os.File, env string) error {
	limit := time.After(o.lockLimit)
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("%s can't be locked: %w", file.Name(), err)
		}
		select {
		case <-ctx.Done():
			return errStopped
		case <-limit:
			return fmt.Errorf("another jmail command is still busy with the login to %s: wait until it ends, or stop it, and try again", env)
		case <-time.After(50 * time.Millisecond):
		}
	}
}
