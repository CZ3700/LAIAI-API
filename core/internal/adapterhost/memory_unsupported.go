//go:build !linux && (!darwin || !cgo)

package adapterhost

func withinMemoryLimit(pid int) bool { return false }
