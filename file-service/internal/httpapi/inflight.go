package httpapi

import (
	"net/http"
	"sync"
	"time"
)

// InFlight counts the requests being handled, so that the process can wait
// for them before it closes what they use.
//
// http.Server.Shutdown waits for the connections, but when its grace period
// expires the server only cuts them: the handlers are still running, and each
// one still has cleanup to do (an interrupted upload releases its row so that
// the caller's retry is not answered 409). Closing the database under them
// would make that cleanup fail.
type InFlight struct {
	wg sync.WaitGroup
}

// Wrap returns next with its requests counted.
func (f *InFlight) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.wg.Add(1)
		defer f.wg.Done()
		next.ServeHTTP(w, r)
	})
}

// Wait waits until no request is being handled, at most for timeout. It
// reports whether they all finished. Call it once the server has stopped
// accepting requests.
func (f *InFlight) Wait(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		f.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
