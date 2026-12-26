/*
 * SPDX-FileCopyrightText: 2026 Norca contributors
 * SPDX-License-Identifier: Apache-2.0
 */

package badger

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// On a full disk the writes fail with an error. When there is space again the same
// database takes writes, every acknowledged entry is there, also after a
// collection of the value log and a restart, and no refused one breaks it.
func TestFullDisk(t *testing.T) {
	for _, c := range []struct {
		name string
		size int   // of a value: in the memtable, or in the value log
		free int64 // enough for a new file or not
	}{
		{"in the log of a memtable", 100, 2 << 20},
		{"at a new memtable", 100, 6 << 20},
		{"in the value log", 20 << 10, 2 << 20},
		{"at a new value log file", 20 << 10, 14 << 20},
	} {
		for _, shift := range []int{0, 17, 35} { // the disk is full at another entry of a transaction
			t.Run(fmt.Sprintf("%s %d", c.name, shift), func(t *testing.T) { testFullDisk(t, c.size+shift, c.free) })
		}
	}
}

func testFullDisk(t *testing.T, size int, free int64) {
	disk := t.TempDir()
	if err := syscall.Mount("tmpfs", disk, "tmpfs", 0, "size=120m"); err != nil {
		t.Skipf("no right to mount: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Unmount(disk, syscall.MNT_DETACH) })
	dir := filepath.Join(disk, "db")
	opt := DefaultOptions(dir).WithSyncWrites(true).WithMemTableSize(8 << 20).WithValueThreshold(4 << 10).
		WithValueLogFileSize(16 << 20).WithNumMemtables(2).WithBaseTableSize(1 << 20).
		WithBlockCacheSize(4 << 20).WithCompression(0).WithLoggingLevel(ERROR)
	db, err := Open(opt)
	require.NoError(t, err)

	dropped := []byte("dropped")
	require.NoError(t, db.Update(func(txn *Txn) error { return txn.Set(dropped, nil) }))

	acked := map[int]int{} // by the number of the key
	put := func(i int) error {
		v := make([]byte, size)
		copy(v, fmt.Sprint(i))
		const keys = 8 // in one transaction
		err := db.Update(func(txn *Txn) error {
			for k := range keys {
				if err := txn.Set([]byte(fmt.Sprintf("k%08d", keys*i+k)), v); err != nil {
					return err
				}
			}
			return nil
		})
		for k := range keys {
			if err == nil {
				acked[keys*i+k] = i
			}
		}
		return err
	}
	check := func(db *DB) {
		t.Helper()
		require.NoError(t, db.View(func(txn *Txn) error {
			for i, v0 := range acked {
				item, err := txn.Get([]byte(fmt.Sprintf("k%08d", i)))
				require.NoErrorf(t, err, "entry %d", i)
				require.NoError(t, item.Value(func(v []byte) error {
					require.Len(t, v, size)
					require.Equal(t, fmt.Sprint(v0), string(v[:len(fmt.Sprint(v0))]))
					return nil
				}))
			}
			return nil
		}))
	}

	// something else fills the disk, all but a few MB
	ballast := filepath.Join(disk, "ballast")
	var st syscall.Statfs_t
	require.NoError(t, syscall.Statfs(disk, &st))
	f, err := os.Create(ballast)
	require.NoError(t, err)
	require.NoError(t, syscall.Fallocate(int(f.Fd()), 0, 0, int64(st.Bavail)*st.Bsize-free))
	require.NoError(t, f.Close())

	i, failed := 0, 0
	for ; failed < 5; i++ {
		require.Less(t, i, 1<<20, "the disk never got full")
		if err := put(i); err != nil {
			require.ErrorContains(t, err, syscall.ENOSPC.Error()) // Wrapf keeps only the text
			failed++
		}
	}
	t.Logf("%d entries acknowledged before the disk was full", len(acked))
	check(db)

	// Dropping a prefix flushes the memtable, for which there may be no space.
	t.Logf("drop on the full disk: %.60v", db.DropPrefix(dropped))
	check(db)
	// Now there is space for a new memtable, but not for the table of the old one.
	fi, err := os.Stat(ballast)
	require.NoError(t, err)
	require.NoError(t, os.Truncate(ballast, fi.Size()-3<<20))
	t.Logf("drop with a little space: %.60v", db.DropPrefix(dropped))
	check(db)

	require.NoError(t, os.Remove(ballast))
	more := 200
	if size < 1<<10 {
		more = 12000 // enough for new memtables
	}
	for end := i + more; i < end; i++ {
		require.NoError(t, put(i))
	}
	check(db)

	require.NoError(t, db.Update(func(txn *Txn) error { return txn.Set(dropped, nil) }))
	require.NoError(t, db.DropPrefix(dropped))
	check(db)

	// The files as they are now, as after the end of the process.
	crashed := t.TempDir()
	require.NoError(t, os.CopyFS(crashed, os.DirFS(dir)))
	after, err := Open(opt.WithDir(crashed).WithValueDir(crashed))
	require.NoError(t, err)
	check(after)
	require.NoError(t, after.Close())

	for db.RunValueLogGC(0.01) == nil {
	}
	check(db)
	require.NoError(t, db.Close())
	db, err = Open(opt)
	require.NoError(t, err)
	check(db)
	require.NoError(t, db.Close())
}
