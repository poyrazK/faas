//go:build !linux

package main

import "errors"

// asFileUser needs Linux to change a thread's identity.
func asFileUser(uid int, fn func() (any, error)) (any, error) {
	if uid >= 0 {
		return nil, errors.New("files outside the workspace need Linux")
	}
	return fn()
}
