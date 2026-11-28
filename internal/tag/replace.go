package tag

import (
	"os"
	"time"
)

// replaceFile renames tmp over path, replacing whatever is there.
//
// It exists because of one Windows rule: a file that is still open cannot be
// replaced, not even by the process that has it open. Go opens a file sharing
// reads and writes but not deletes, so os.Rename over a file this package opened
// itself fails with "Access is denied" — which is exactly what every rewrite
// here used to do, and the reason lyrics and covers were never written into an
// existing track on Windows no matter how often the batch was run.
//
// The callers close their own handle first; this function only adds patience for
// the other holder — a player, an antivirus scan — that lets go a moment later.
// Three short attempts turn "the write failed" into "the write landed a tenth of
// a second late", and no attempt at all is read-only media.
//
// A failure is returned with the temporary still in place: the callers' deferred
// cleanup removes it on their error path, which is the only path that can reach
// here with an error.
func replaceFile(tmp, path string) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 50 * time.Millisecond)
		}
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
	}
	return err
}
