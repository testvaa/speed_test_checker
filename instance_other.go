//go:build !windows

package main

import "time"

// Один экземпляр проверяется только на Windows (именованный мьютекс).
func singleInstanceAcquire(time.Duration) bool { return true }
func singleInstanceRelease()                   {}
