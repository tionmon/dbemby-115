//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"syscall"
	"unsafe"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW       = kernel32.NewProc("CreateMutexW")
	procWaitForSingleObj   = kernel32.NewProc("WaitForSingleObject")
	procReleaseMutex       = kernel32.NewProc("ReleaseMutex")
)

const (
	waitObject0    = 0x00000000
	waitAbandoned  = 0x00000080
)

// acquireFlushLock acquires a per-outbox Windows Named Mutex to prevent concurrent playlog-flush instances
// from double-scanning and double-posting the same outbox files.
func acquireFlushLock(outboxDir string, waitMs uint32) (func(), bool) {
	sum := sha256.Sum256([]byte("dbemby-playlog:" + outboxDir))
	name := `Local\dbemby_playlog_` + hex.EncodeToString(sum[:8])
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return func() {}, true
	}
	h, _, _ := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if h == 0 {
		return func() {}, true
	}
	r, _, _ := procWaitForSingleObj.Call(h, uintptr(waitMs))
	if r != waitObject0 && r != waitAbandoned {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return func() {}, false
	}
	return func() {
		_, _, _ = procReleaseMutex.Call(h)
		_ = syscall.CloseHandle(syscall.Handle(h))
	}, true
}
