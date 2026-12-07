//go:build !windows

package main

// ensureSingleInstance 在非 Windows 平台上不做限制。
func ensureSingleInstance() bool { return true }
