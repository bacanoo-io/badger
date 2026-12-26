/*
 * SPDX-FileCopyrightText: 2026 Norca contributors
 * SPDX-License-Identifier: Apache-2.0
 * Modified in 2026 by the Norca contributors, see NORCA.md.
 */

package mmap

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A map is created, written, synced, made longer and shorter, and read again.
func TestMmapFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	m, err := OpenMmapFile(path, os.O_CREATE|os.O_RDWR, 1<<20)
	require.ErrorIs(t, err, NewFile)
	require.Len(t, m.Data, 1<<20)
	copy(m.Data, "first")
	require.NoError(t, m.Sync())
	require.NoError(t, Msync(m.Data))

	require.NoError(t, m.Truncate(3<<20))
	require.Len(t, m.Data, 3<<20)
	copy(m.Data[2<<20:], "second")
	require.NoError(t, m.Sync())
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Len(t, b, 3<<20)
	require.Equal(t, "first", string(b[:5]))
	require.Equal(t, "second", string(b[2<<20:2<<20+6]))

	require.NoError(t, m.Truncate(4096))
	require.NoError(t, m.Close(5))
	b, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "first", string(b))

	// a read-only map can't be synced on some systems, but opened and closed
	m, err = OpenMmapFile(path, os.O_RDONLY, 0)
	require.NoError(t, err)
	require.Equal(t, "first", string(m.Data))
	require.NoError(t, Munmap(m.Data))
	require.NoError(t, m.Fd.Close())
}
