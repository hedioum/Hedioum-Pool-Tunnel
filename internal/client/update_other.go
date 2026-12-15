//go:build !darwin && !(linux && !android)

package client

// desktopUpdates: this system's service does not update itself.
func desktopUpdates(string) updatePlatform { return updatePlatform{} }
