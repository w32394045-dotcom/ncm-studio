//go:build windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
)

// openBrowser hands the URL to whatever program owns http:// links.
//
// rundll32 rather than `cmd /c start`: start needs an empty title argument to
// cope with a quoted URL, spawns a console of its own and shows up as a second
// window. rundll32 is on every supported Windows and returns immediately.
func openBrowser(url string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

// holdOnStartupFailure keeps the console window open when the program was
// started by double-clicking it. Windows destroys the console together with the
// process, so a message printed and exited on is a message nobody ever reads —
// which is exactly the "it flashes and disappears" report. Only an interactive
// console is held: a scheduled task or a pipe must not block on stdin.
func holdOnStartupFailure(msg string, dirs startupDirs) {
	if !interactiveConsole() {
		return
	}
	fmt.Fprintf(os.Stderr, "\nncm-studio could not start: %s\n\n", msg)
	fmt.Fprintln(os.Stderr, "directories:")
	fmt.Fprintf(os.Stderr, "  scanning : %s\n", dirs.Scan)
	fmt.Fprintf(os.Stderr, "  output   : %s\n", dirs.Output)
	fmt.Fprintf(os.Stderr, "  workspace: %s\n", dirs.Workspace)
	fmt.Fprintf(os.Stderr, "  settings : %s\n", dirs.Settings)
	fmt.Fprint(os.Stderr, "\npress Enter to close this window...")
	// The error is already logged; a failed read just means stdin is not a
	// console after all, and exiting is still the right next step.
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
