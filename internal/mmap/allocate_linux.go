/*
 * SPDX-FileCopyrightText: 2026 Norca contributors
 * SPDX-License-Identifier: Apache-2.0
 */

package mmap

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// allocate makes the file at least off+n bytes long and reserves the blocks of
// that range on the disk. A file that is only made longer has holes: a write
// through the memory map into a hole of a full disk ends the process with SIGBUS,
// while here the caller gets ENOSPC. File systems that can't reserve get the holes.
func allocate(fd *os.File, off, n int64) error {
	for {
		err := unix.Fallocate(int(fd.Fd()), 0, off, n)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EOPNOTSUPP), errors.Is(err, unix.ENOSYS):
			return extend(fd, off+n)
		default:
			return os.NewSyscallError("fallocate", err)
		}
	}
}
