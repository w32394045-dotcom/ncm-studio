package tag

import (
	"fmt"
	"os"
	"time"
)

// createTemp opens "<name>.part" for a rewrite, replacing a leftover one.
//
// Every writer here stages through that name, and a run that was stopped
// mid-copy — the batch cancelled, the program closed, the machine off — can
// leave one behind. On an exFAT volume a half-written file can come back
// *unreadable* rather than merely stale: creating it again fails with "the file
// or directory is corrupted and unreadable", and from then on every attempt on
// that track fails the same way, forever, with nothing on the page that suggests
// deleting a hidden file. The temp is this package's own and is never wanted
// across runs, so the repair is to remove it and try once more — after dropping
// a read-only attribute, which a half-written file can also carry.
func createTemp(path string, perm os.FileMode) (string, *os.File, error) {
	name := path
	open := func() (*os.File, error) {
		return os.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	}
	f, err := open()
	if err == nil {
		return name, f, nil
	}
	if rmErr := os.Remove(name); rmErr != nil && !os.IsNotExist(rmErr) {
		if chmodErr := os.Chmod(name, 0o666); chmodErr == nil {
			_ = os.Remove(name)
		}
	}
	if f, err = open(); err == nil {
		return name, f, nil
	}
	// The old temp cannot be freed — delete-pending, or a scanner holding it —
	// so the rewrite is staged under a name of its own and renamed into place.
	name = fmt.Sprintf("%s.%d.part", path, time.Now().UnixNano())
	f, err = os.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	return name, f, err
}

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
