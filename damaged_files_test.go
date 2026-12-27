/*
 * SPDX-FileCopyrightText: 2026 Norca contributors
 * SPDX-License-Identifier: Apache-2.0
 */

package badger

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func damagedFilesOptions(dir string) Options {
	return DefaultOptions(dir).WithSyncWrites(true).WithMemTableSize(8 << 20).WithLoggingLevel(ERROR)
}

func putKeys(t *testing.T, db *DB, from, to int) {
	require.NoError(t, db.Update(func(txn *Txn) error {
		for i := from; i < to; i++ {
			if err := txn.Set([]byte(fmt.Sprintf("key%03d", i)), make([]byte, 100)); err != nil {
				return err
			}
		}
		return nil
	}))
}

func requireKeys(t *testing.T, db *DB, n int) {
	require.NoError(t, db.View(func(txn *Txn) error {
		for i := range n {
			_, err := txn.Get([]byte(fmt.Sprintf("key%03d", i)))
			require.NoError(t, err, i)
		}
		return nil
	}))
}

func copyFiles(t *testing.T, from, to, pattern string) {
	files, err := filepath.Glob(filepath.Join(from, pattern))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(to, filepath.Base(file)), data, 0o600))
	}
}

// A table that lost a part gives an error that names it. The process does not end.
func TestDamagedTable(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(damagedFilesOptions(dir))
	require.NoError(t, err)
	putKeys(t, db, 0, 100)
	require.NoError(t, db.Close())
	file := filepath.Join(dir, "000001.sst")
	whole, err := os.ReadFile(file)
	require.NoError(t, err)

	damaged := map[string][]byte{"zeros": make([]byte, len(whole))}
	for _, size := range []int{0, 1, 5, 40, len(whole) / 4, len(whole) / 2, len(whole) - 40, len(whole) - 5, len(whole) - 1} {
		damaged[fmt.Sprint("size ", size)] = whole[:size]
		zeros := make([]byte, len(whole))
		copy(zeros, whole[:size])
		damaged[fmt.Sprint("zeros after ", size)] = zeros
	}
	for name, data := range damaged {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(file, data, 0o600))
			_, err := Open(damagedFilesOptions(dir))
			require.ErrorContains(t, err, "000001.sst")
		})
	}

	require.NoError(t, os.WriteFile(file, whole, 0o600))
	db, err = Open(damagedFilesOptions(dir))
	require.NoError(t, err)
	requireKeys(t, db, 100)
	require.NoError(t, db.Close())
}

// A manifest that has lost entries does not open as a database without their tables. It
// stays as it is, so that the next start says the same.
func TestManifestLostEntries(t *testing.T) {
	dir := t.TempDir()
	for i := range 3 { // each of them adds a table
		db, err := Open(damagedFilesOptions(dir))
		require.NoError(t, err)
		putKeys(t, db, i*10, i*10+10)
		require.NoError(t, db.Close())
	}
	tables, err := filepath.Glob(filepath.Join(dir, "*.sst"))
	require.NoError(t, err)
	require.Len(t, tables, 3)
	file := filepath.Join(dir, ManifestFilename)
	whole, err := os.ReadFile(file)
	require.NoError(t, err)

	for _, size := range []int{len(whole) / 3, len(whole) / 2, len(whole) - 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			require.NoError(t, os.WriteFile(file, whole[:size], 0o600))
			for range 2 {
				_, err := Open(damagedFilesOptions(dir))
				require.ErrorContains(t, err, "MANIFEST has lost its end")
			}
			left, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Len(t, left, size)
			after, err := filepath.Glob(filepath.Join(dir, "*.sst"))
			require.NoError(t, err)
			require.Equal(t, tables, after)
		})
	}

	require.NoError(t, os.WriteFile(file, whole, 0o600))
	db, err := Open(damagedFilesOptions(dir))
	require.NoError(t, err)
	requireKeys(t, db, 30)
	require.NoError(t, db.Close())
}

// The process ended while it wrote the entry of a new table: the log of the memtable still
// has the data, and the database opens.
func TestManifestIncompleteEntry(t *testing.T) {
	for _, tableIsWhole := range []bool{true, false} {
		t.Run(fmt.Sprint(tableIsWhole), func(t *testing.T) {
			dir, crashed := t.TempDir(), t.TempDir()
			db, err := Open(damagedFilesOptions(dir))
			require.NoError(t, err)
			putKeys(t, db, 0, 10)
			require.NoError(t, db.Close())
			db, err = Open(damagedFilesOptions(dir))
			require.NoError(t, err)
			putKeys(t, db, 10, 20)
			copyFiles(t, dir, crashed, "*.mem")
			require.NoError(t, db.Close())
			copyFiles(t, dir, crashed, "*.sst")
			copyFiles(t, dir, crashed, "*.vlog")
			copyFiles(t, dir, crashed, "KEYREGISTRY")
			copyFiles(t, dir, crashed, ManifestFilename)
			if !tableIsWhole {
				require.NoError(t, os.Truncate(filepath.Join(crashed, "000002.sst"), 100))
			}
			file := filepath.Join(crashed, ManifestFilename)
			info, err := os.Stat(file)
			require.NoError(t, err)
			require.NoError(t, os.Truncate(file, info.Size()-3))

			for range 2 {
				db, err = Open(damagedFilesOptions(crashed))
				require.NoError(t, err)
				requireKeys(t, db, 20)
				require.NoError(t, db.Close())
			}
		})
	}
}
