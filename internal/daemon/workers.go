package daemon

// workers are what a server runs beside its routes, each on a goroutine of its
// own.
type workers struct{ started []worker }

type worker struct {
	// does says in the log what the worker does.
	does  string
	ended chan struct{}
}

// start runs work, which does what does says.
func (w *workers) start(does string, work func()) {
	ended := make(chan struct{})
	w.started = append(w.started, worker{does: does, ended: ended})
	go func() {
		defer close(ended)
		work()
	}()
}

// wait returns once every worker has ended or giveUp is closed, with what the
// workers that have not ended by then do.
func (w *workers) wait(giveUp <-chan struct{}) (unfinished []string) {
	for _, worker := range w.started {
		select {
		case <-worker.ended:
			continue
		case <-giveUp:
		}
		// It may have ended as well, and select takes either.
		select {
		case <-worker.ended:
		default:
			unfinished = append(unfinished, worker.does)
		}
	}
	return unfinished
}
