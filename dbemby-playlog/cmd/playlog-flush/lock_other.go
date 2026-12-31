//go:build !windows

package main

func acquireFlushLock(_ string, _ uint32) (func(), bool) {
	return func() {}, true
}
