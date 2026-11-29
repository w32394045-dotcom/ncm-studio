//go:build !windows

package web

// platformRoots offers the container paths a Linux or Android build can be
// pointed at. Anything missing is dropped before it reaches the page.
func platformRoots() []rootCandidate {
	return []rootCandidate{
		{"storage", "/storage/emulated/0"},
		{"sdcard", "/sdcard"},
		{"downloads", "/storage/emulated/0/Download"},
		{"music", "/storage/emulated/0/Music"},
		{"root", "/"},
	}
}
