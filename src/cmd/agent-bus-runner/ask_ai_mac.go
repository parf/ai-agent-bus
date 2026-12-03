//go:build linux || darwin

package main

// The Mac's launcher place builds on Linux too, so its layout is tested there.

// macOS binds a socket path of at most 103 bytes.
const askAIMacSocketMax = 103

// A Mac session keeps its sockets in the person's private temporary
// directory, under names short enough to bind.
func askAIMacPlace(base, tmux, workdir string) askAIPlace {
	return askAIPlace{base: base, job: "ch-", bridge: "c.sock", maxSocket: askAIMacSocketMax, tmux: tmux, workdir: workdir}
}

// Ask AI answers on the two systems that have a session.
func askAISupported(goos string) bool { return goos == "linux" || goos == "darwin" }
