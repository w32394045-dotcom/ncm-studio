//go:build !windows

package main

import (
	"os"
	"os/exec"
	"runtime"
)

// openBrowser starts the platform's URL handler.
//
// Platforms without one are a no-op rather than an error: printing the address
// is enough there, and there is nothing sensible to launch on a phone or a
// headless server. A Linux box with no display is treated the same way, because
// xdg-open would either fail loudly or start a text browser nobody asked for.
func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return nil
		}
		return exec.Command("xdg-open", url).Start()
	default:
		return nil
	}
}

// holdOnStartupFailure is a Windows behaviour: elsewhere the terminal a failed
// start was launched from is still there, so there is nothing to hold open.
func holdOnStartupFailure(msg string, dirs startupDirs) {}
