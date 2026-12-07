//go:build !windows

package wintask

// Notify 在非 Windows 平台上是空操作。
func Notify(className string, st State) error { return nil }

// Reset 在非 Windows 平台上是空操作。
func Reset(className string) {}

// Ack 在非 Windows 平台上是空操作。
func Ack(className string) error { return nil }
