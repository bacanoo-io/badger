//go:build !linux

/*
 * SPDX-FileCopyrightText: 2026 Norca contributors
 * SPDX-License-Identifier: Apache-2.0
 */

package mmap

import "os"

// allocate makes the file at least off+n bytes long. Windows reserves the space
// with it; other systems may leave a hole.
func allocate(fd *os.File, off, n int64) error {
	return extend(fd, off+n)
}
