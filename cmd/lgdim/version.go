package main

import "runtime/debug"

// version is set by "make dist" (-ldflags "-X main.version=v0.1.1").
var version string

// versionString falls back to what the Go toolchain recorded, which is the
// module version for "go install ...@v0.1.1".
func versionString() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(unknown)"
}
