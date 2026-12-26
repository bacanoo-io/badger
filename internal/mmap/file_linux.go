/*
 * SPDX-FileCopyrightText: © Hypermode Inc. <hello@hypermode.com>
 * SPDX-License-Identifier: Apache-2.0
 * Modified in 2026 by the Norca contributors, see NORCA.md.
 */

package mmap

import (
	"fmt"
)

// Truncate would truncate the mmapped file to the given size. On Linux, we truncate
// the underlying file and then call mremap, but on other systems, we unmap first,
// then truncate, then re-map.
func (m *MmapFile) Truncate(maxSz int64) error {
	if err := m.Sync(); err != nil {
		return fmt.Errorf("while sync file: %s, error: %v\n", m.Fd.Name(), err)
	}
	if maxSz > int64(len(m.Data)) {
		if err := allocate(m.Fd, 0, maxSz); err != nil {
			return fmt.Errorf("while growing file: %s, error: %w", m.Fd.Name(), err)
		}
		m.reserved = maxSz
	} else if err := m.Fd.Truncate(maxSz); err != nil {
		return fmt.Errorf("while truncate file: %s, error: %v\n", m.Fd.Name(), err)
	}

	m.reserved = min(m.reserved, maxSz)
	var err error
	m.Data, err = mremap(m.Data, int(maxSz)) // Mmap up to max size.
	return err
}
