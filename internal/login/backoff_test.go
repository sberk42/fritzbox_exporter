package login

import (
	"errors"
	"testing"
	"time"
)

var errRejected = errors.New("rejected")

func newTestBackoff() (*Backoff, *time.Time) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return &Backoff{Now: func() time.Time { return now }}, &now
}

func assertPausedFor(t *testing.T, b *Backoff, now *time.Time, want time.Duration) {
	t.Helper()

	*now = now.Add(want - time.Second)
	if err := b.Check(); !errors.Is(err, errRejected) {
		t.Fatalf("login not paused %s after the rejection: %v", want-time.Second, err)
	}

	*now = now.Add(time.Second)
	if err := b.Check(); err != nil {
		t.Fatalf("login still paused %s after the rejection: %v", want, err)
	}
}

func TestZeroValueAllowsLogin(t *testing.T) {
	var b Backoff
	if err := b.Check(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRejectedDoublesPauseUpToMaximum(t *testing.T) {
	b, now := newTestBackoff()

	for _, minutes := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		b.Rejected(errRejected, 0)
		assertPausedFor(t, b, now, minutes*time.Minute)
	}
}

func TestRejectedHonorsLongerBlockTime(t *testing.T) {
	b, now := newTestBackoff()

	b.Rejected(errRejected, 3*time.Hour)
	assertPausedFor(t, b, now, 3*time.Hour)

	b.Rejected(errRejected, time.Second)
	assertPausedFor(t, b, now, 2*time.Minute)
}

func TestBlockedDoesNotCountAsRejection(t *testing.T) {
	b, now := newTestBackoff()

	b.Blocked(errRejected, 10*time.Second)
	assertPausedFor(t, b, now, 10*time.Second)

	b.Rejected(errRejected, 0)
	assertPausedFor(t, b, now, time.Minute)
}

func TestAcceptedResets(t *testing.T) {
	b, now := newTestBackoff()

	b.Rejected(errRejected, 0)
	b.Rejected(errRejected, 0)
	b.Accepted()
	if err := b.Check(); err != nil {
		t.Fatalf("login paused after success: %v", err)
	}

	b.Rejected(errRejected, 0)
	assertPausedFor(t, b, now, time.Minute)
}
