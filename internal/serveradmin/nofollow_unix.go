//go:build unix

package serveradmin

import "syscall"

// noFollow opens a file but never a link in its place.
const noFollow = syscall.O_NOFOLLOW
