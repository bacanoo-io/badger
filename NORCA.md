# Changes for Norca

This branch is Badger v4.9.6 with the changes that Norca needs for its Raft log and
its client state. Each of them is about data that must not be lost, or a process
that must not end, when the disk is full or a file is damaged. Tests:
`full_disk_linux_test.go`, `damaged_files_test.go`, `internal/mmap/*_test.go`.

- `internal/mmap` has the code for memory-mapped files of
  [Ristretto](https://github.com/dgraph-io/ristretto) v2.2.0 (`z/file*.go`,
  `z/mmap*.go`, `z/mremap*.go`, Apache-2.0), with these changes:
  - The blocks of a file are reserved on the disk before they are written through
    the map, on Linux with `fallocate`. Without it a write on a full disk ends the
    process with `SIGBUS`. The value log and the logs of the memtables reserve
    4 MB at a time.
  - On Windows a sync writes the file to the disk (`FlushViewOfFile`,
    `FlushFileBuffers`). It did nothing before.
  - A file that could not be created for want of space is removed.
- The log of a memtable gets the space for a whole transaction first. The replay
  ends at a transaction that is not complete, and would lose those after it.
- `ensureRoomForWrite` and `DropPrefix` replace the memtable only when the new one,
  and the table of the old one, are written. Before, the process ended at one of the
  next writes.
- A failed sync of the value log is returned to the writer, not only logged.
- `memTable.maxVersion` is atomic: `MaxVersion` reads it while it is written.
- A table file that is damaged or lacks a part gives an error of `Open` that names
  the file. Before, the process ended.
- A manifest that lacks a part of its last entry is accepted only when no table is
  there with data that is newer than that of the tables it names and of the logs of the
  memtables. A process that ends while it writes an entry leaves none. Such a table
  means that the manifest has lost more, and `Open` returns an error and changes
  nothing. Before, it removed the table and opened the rest, which could be an empty
  database. This needs `SyncWrites`. A manifest that ends exactly after an entry is
  not recognized.
