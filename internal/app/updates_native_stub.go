//go:build !android || !cgo

package app

func nativeAndroidUpdates() *androidUpdateHost { return nil }
