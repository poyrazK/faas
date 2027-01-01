//go:build linux

package main

import (
	"fmt"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// asFileUser runs fn with uid's filesystem identity, and with guest-init's
// own when uid is negative. The identity is one thread's: fn gets a thread
// of its own, which ends with it, so no other goroutine ever runs on a
// thread that changed. Leaving fsuid 0 also drops the thread's filesystem
// capabilities, so the kernel checks fn's paths as it checks the user's.
func asFileUser(uid int, fn func() (any, error)) (any, error) {
	if uid < 0 {
		return fn()
	}
	var res any
	err := onOwnThread(func() error {
		if err := becomeFileUser(uid); err != nil {
			return err
		}
		var err error
		res, err = fn()
		return err
	})
	return res, err
}

// onOwnThread runs fn on a thread that ends with it, and waits.
func onOwnThread(fn func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if unix.Gettid() == os.Getpid() {
			// The process's first thread cannot end: it would stay changed
			// for good. Held here, it cannot be the next one fn gets.
			err := onOwnThread(fn)
			runtime.UnlockOSThread()
			done <- err
			return
		}
		// Never unlocked: the runtime ends the thread with the goroutine.
		done <- fn()
	}()
	return <-done
}

func becomeFileUser(uid int) error {
	// The raw call changes this thread's groups alone; syscall.Setgroups
	// would change every thread's.
	if _, _, errno := unix.RawSyscall(unix.SYS_SETGROUPS, 0, 0, 0); errno != 0 {
		return fmt.Errorf("drop the supplementary groups: %w", errno)
	}
	if err := unix.Setfsgid(uid); err != nil {
		return fmt.Errorf("set the file group: %w", err)
	}
	if err := unix.Setfsuid(uid); err != nil {
		return fmt.Errorf("set the file user: %w", err)
	}
	// setfsuid reports no failure; asking for an impossible id answers the
	// one in force.
	if now, _ := unix.SetfsuidRetUid(-1); now != uid {
		return fmt.Errorf("the file user is %d, want %d", now, uid)
	}
	if now, _ := unix.SetfsgidRetGid(-1); now != uid {
		return fmt.Errorf("the file group is %d, want %d", now, uid)
	}
	return nil
}
