//go:build (!darwin || !cgo) && (!linux || (!amd64 && !arm64))

package main

func isolate() bool { return false }
