//go:build !darwin && !windows && !(linux && !android)

package client

// desktopUpdates: this system's service does not update itself.
func desktopUpdates(string) updatePlatform { return updatePlatform{} }
