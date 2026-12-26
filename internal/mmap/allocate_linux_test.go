/*
 * SPDX-FileCopyrightText: 2026 Norca contributors
 * SPDX-License-Identifier: Apache-2.0
 */

package mmap

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// On a full disk the open and the growth return an error, instead of a SIGBUS at
// a later write into the map.
func TestMmapFile_FullDisk(t *testing.T) {
	disk := t.TempDir()
	if err := syscall.Mount("tmpfs", disk, "tmpfs", 0, "size=2m"); err != nil {
		t.Skipf("no right to mount: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(disk, syscall.MNT_DETACH) })

	_, err := OpenMmapFile(filepath.Join(disk, "large"), os.O_CREATE|os.O_RDWR, 8<<20)
	require.ErrorIs(t, err, unix.ENOSPC)
	require.NoFileExists(t, filepath.Join(disk, "large")) // so that it can be tried again

	m, err := OpenMmapFile(filepath.Join(disk, "small"), os.O_CREATE|os.O_RDWR, 1<<20)
	require.ErrorIs(t, err, NewFile)
	require.ErrorIs(t, m.Truncate(8<<20), unix.ENOSPC)
	for i := range m.Data { // the blocks are there
		m.Data[i] = 1
	}
	require.NoError(t, m.Close(-1))
}

// A growing file takes the space on the disk as it is asked for.
func TestMmapFile_Reserve(t *testing.T) {
	disk := t.TempDir()
	if err := syscall.Mount("tmpfs", disk, "tmpfs", 0, "size=10m"); err != nil {
		t.Skipf("no right to mount: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(disk, syscall.MNT_DETACH) })

	m, err := OpenGrowingFile(filepath.Join(disk, "log"), os.O_CREATE|os.O_RDWR, 64<<20)
	require.ErrorIs(t, err, NewFile)
	require.Len(t, m.Data, 64<<20)
	blocks := func() int64 {
		var st syscall.Stat_t
		require.NoError(t, syscall.Fstat(int(m.Fd.Fd()), &st))
		return st.Blocks * 512
	}
	require.EqualValues(t, reserveStep, blocks())

	require.NoError(t, m.Reserve(reserveStep))
	require.EqualValues(t, reserveStep, blocks())
	require.NoError(t, m.Reserve(reserveStep+1))
	require.EqualValues(t, 2*reserveStep+1, m.reserved)

	require.ErrorIs(t, m.Reserve(m.reserved+1), unix.ENOSPC)
	require.EqualValues(t, 2*reserveStep+1, m.reserved)
	for i := range m.Data[:m.reserved] {
		m.Data[i] = 1
	}
	require.NoError(t, m.Close(-1))
}
