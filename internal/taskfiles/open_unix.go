//go:build !windows

package taskfiles

import "syscall"

// oNonblock: on open we do not block on a FIFO (we check the type only after Lstat).
const oNonblock = syscall.O_NONBLOCK
