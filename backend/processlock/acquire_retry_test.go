package processlock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireWaitsOutABriefStatusProbe(t *testing.T) {
	withConfigHome(t)
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// Hold the guard the way ReadActive does while it probes.
	probe, err := createLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(2 * acquireRetryDelay)
		_ = probe.Close()
	}()

	lock, err := Acquire("daemon")
	<-released
	if err != nil {
		t.Fatalf("Acquire during a status probe = %v, want success", err)
	}
	t.Cleanup(func() {
		if err := lock.Release(); err != nil {
			t.Error(err)
		}
	})
}

func TestAcquireStillRefusesARunningOwner(t *testing.T) {
	withConfigHome(t)
	owner, err := Acquire("gui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := owner.Release(); err != nil {
			t.Error(err)
		}
	})
	if _, err := Acquire("daemon"); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Acquire = %v, want ErrAlreadyRunning", err)
	}
}
