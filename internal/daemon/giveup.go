package daemon

import (
	"context"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

const (
	// silenceCheckEvery spaces the looks for sessions without a sign.
	silenceCheckEvery = 20 * time.Second
	// checksOfSilence is how many looks in a row find some in an account before
	// they are given up. When a PC wakes up after days, every sign is old, and a
	// drive, or claude, can take minutes to be back. It counts looks and not time,
	// as a PC that sleeps makes none.
	checksOfSilence = 12
)

// giveUpUnheard gives up the sessions without a sign for domain.UnheardAfter, until
// ctx ends. A list shows or misses each open session of its account, so where some
// go on without a sign, there was no list. No poll can give them up: one that hangs
// doesn't come back to tell.
func (s *instance) giveUpUnheard(ctx context.Context) {
	found := make(map[domain.ConfigDir]int)
	for s.after.Sleep(ctx, silenceCheckEvery) {
		for _, dir := range s.tracker.KnownDirs() {
			if !s.tracker.Unheard(dir) {
				found[dir] = 0
			} else if found[dir]++; found[dir] >= checksOfSilence {
				s.tracker.GiveUp(dir)
			}
		}
	}
}
