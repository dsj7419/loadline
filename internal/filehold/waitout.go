package filehold

import "time"

// maxPause caps the pause between two tries.
const maxPause = 100 * time.Millisecond

// WaitOut calls try until it succeeds or fails with an error that held does
// not take for a hold, and returns what the last call returned. It pauses
// before each new try, 1 ms at first and twice as long each time up to
// maxPause, and gives up when the next one would not come before deadline.
// The first try comes even after deadline.
func WaitOut(deadline time.Time, held func(error) bool, try func() error) error {
	pause := time.Millisecond
	for {
		err := try()
		if err == nil || !held(err) || !time.Now().Add(pause).Before(deadline) {
			return err
		}
		time.Sleep(pause)
		pause = min(2*pause, maxPause)
	}
}
