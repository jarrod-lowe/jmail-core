package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTheLock(t *testing.T) {
	o := newWorld(t).outside
	unlock, err := o.lock(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	other, err := o.lock(t.Context(), "prod")
	if err != nil {
		t.Fatalf("another environment is locked too: %v", err)
	}
	other()

	// Somebody who waits gets it.
	got := make(chan error)
	go func() {
		again, err := o.lock(t.Context(), "test")
		if err == nil {
			again()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("two have it at once: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	if err := <-got; err != nil {
		t.Fatal(err)
	}

	dir, err := o.configDir()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{"jmail": 0o700 | os.ModeDir, "jmail/test.lock": 0o600} {
		if info, err := os.Stat(filepath.Join(dir, path)); err != nil || info.Mode() != want {
			t.Errorf("%s is %v, %v", path, info, err)
		}
	}
}

func TestTheLockIsHeld(t *testing.T) {
	for _, command := range [][]string{{"logout"}, {"call", "GET", "/v1/startup"}} {
		t.Run(command[0], func(t *testing.T) {
			w := newCallWorld(t)
			unlock, err := w.outside.lock(t.Context(), "test")
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()

			w.outside.lockLimit = 20 * time.Millisecond
			_, err = w.run(t.Context(), command...)
			failsWith(t, err, "another jmail command", "test")

			w.outside.lockLimit = time.Minute
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(20*time.Millisecond, cancel)
			start := time.Now()
			_, err = w.run(ctx, command...)
			failsWith(t, err, "stopped")
			if waited := time.Since(start); waited > 10*time.Second {
				t.Errorf("it took %v to stop", waited)
			}
			if len(w.events()) != 0 {
				t.Errorf("what happened is %q", w.events())
			}
			w.store.only(t, oldToken)
		})
	}
}
