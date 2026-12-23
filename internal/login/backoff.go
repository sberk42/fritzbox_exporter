// Package login paces login attempts against a FRITZ!Box.
package login

import (
	"fmt"
	"time"
)

const (
	initialDelay = 1 * time.Minute
	maxDelay     = 1 * time.Hour
)

// Backoff keeps a client from sending rejected credentials over and over again, since the FRITZ!Box
// blocks logins after failed attempts. The pause doubles with every rejection up to maxDelay.
//
// The zero value is ready to use. It is not safe for concurrent use.
type Backoff struct {
	Now func() time.Time // clock, defaults to time.Now

	delay  time.Duration
	until  time.Time
	reason error
}

// Check returns an error while logins are paused, no credentials must be sent then.
func (b *Backoff) Check() error {
	if remaining := b.until.Sub(b.now()); remaining > 0 {
		return fmt.Errorf("login paused for %s: %w", remaining.Round(time.Second), b.reason)
	}
	return nil
}

// Rejected pauses logins after credentials were rejected, at least for the block time given by the FRITZ!Box.
func (b *Backoff) Rejected(reason error, blockTime time.Duration) {
	b.delay = min(max(2*b.delay, initialDelay), maxDelay)
	b.Blocked(reason, max(b.delay, blockTime))
}

// Blocked pauses logins for the given time, without counting it as a rejection of the credentials.
func (b *Backoff) Blocked(reason error, blockTime time.Duration) {
	b.reason = reason
	b.until = b.now().Add(blockTime)
}

// Accepted resets the backoff after a successful login.
func (b *Backoff) Accepted() {
	b.delay = 0
	b.until = time.Time{}
	b.reason = nil
}

func (b *Backoff) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}
