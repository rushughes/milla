package main

import (
	"os"
	"syscall"
)

func lunaLockPath() string {
	if path := os.Getenv("MILLA_LUNA_LOCK"); path != "" {
		return path
	}

	return "/var/lock/milla-luna.lock"
}

func withLunaLock(fn func() (string, error)) (string, error) {
	f, err := os.OpenFile(lunaLockPath(), os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return "", err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)

	return fn()
}
