//go:build (darwin && cgo) || (linux && (amd64 || arm64))

package main

import (
	"errors"
	"runtime"

	"golang.org/x/sys/unix"
)

func isolate() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) != nil || !restrictProcess() {
		return false
	}
	// These probes never contact an upstream or create a file. Isolation must be enforced
	// for the entire process, not merely by omitting APIs from the JS realm.
	denied := func(err error) bool { return errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) }
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err == nil {
		// Seatbelt permits socket creation and rejects the outbound connection.
		// Probe only loopback port 0, which cannot host a listener.
		err = unix.Connect(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}})
		unix.Close(fd)
	}
	if !denied(err) {
		return false
	}
	for _, flags := range []int{unix.O_RDONLY, unix.O_WRONLY} {
		fd, err = unix.Open("/dev/null", flags, 0)
		if !denied(err) {
			if fd >= 0 {
				unix.Close(fd)
			}
			return false
		}
	}
	return true
}
