package cli

import (
	"context"
	"errors"
	"flag"
	"sync"

	"github.com/akisaya/scc/internal/s3x"
)

const defaultJobs = 4

// jobsFlag adds -j, the number of files a transfer moves at once.
func jobsFlag(fs *flag.FlagSet) *int {
	return fs.Int("j", defaultJobs, "files to transfer at once")
}

func checkJobs(n int) error {
	if n < 1 {
		return usagef("-j takes a count of 1 or more, got %d", n)
	}
	return nil
}

// jobFailure is a job that returned an error.
type jobFailure struct {
	index int
	err   error
}

// runJobs runs job(0) to job(count-1) in order on up to n goroutines. After
// the first failure, or once ctx is cancelled, no new job starts and the ones
// already running finish. It returns the failures in the order they happened
// and how many jobs never started.
func runJobs(ctx context.Context, n, count int, job func(i int) error) (failures []jobFailure, notStarted int) {
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		next    int
		stopped bool
	)
	take := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if stopped || next == count || ctx.Err() != nil {
			return 0, false
		}
		next++
		return next - 1, true
	}
	for range min(n, count) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i, ok := take()
				if !ok {
					return
				}
				if err := job(i); err != nil {
					mu.Lock()
					failures = append(failures, jobFailure{i, err})
					stopped = true
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return failures, count - next
}

// jobsFailed turns a transfer's failures into the command's error: the first
// failure, named, with the count of files never attempted. Any further
// failures are printed above it, except cancellations, which only echo the
// Ctrl-C that caused them.
func jobsFailed(progress *transfer, failures []jobFailure, name func(i int) string, notStarted int) error {
	if len(failures) == 0 {
		return nil
	}
	for _, f := range failures[1:] {
		if !errors.Is(f.err, context.Canceled) {
			progress.warn("failed %s: %s\n", name(f.index), s3x.Describe(f.err))
		}
	}
	return transferFailed(name(failures[0].index), failures[0].err, notStarted)
}
