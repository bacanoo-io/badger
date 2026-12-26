/*
 * SPDX-FileCopyrightText: © Hypermode Inc. <hello@hypermode.com>
 * SPDX-License-Identifier: Apache-2.0
 * Modified in 2026 by the Norca contributors, see NORCA.md.
 */

package mmap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// MmapFile represents an mmapd file and includes both the buffer to the data
// and the file descriptor.
type MmapFile struct {
	Data []byte
	Fd   *os.File

	// growing is set for a file of OpenGrowingFile. The blocks of its first
	// reserved bytes are on the disk, those after them may be holes.
	growing  bool
	reserved int64
}

// reserveStep is how far ahead of the data a growing file gets its blocks.
const reserveStep = 4 << 20

var NewFile = errors.New("Create a new file")

// extend makes the file size bytes long, unless it is longer already.
func extend(fd *os.File, size int64) error {
	fi, err := fd.Stat()
	if err != nil || fi.Size() >= size {
		return err
	}
	return fd.Truncate(size)
}

func OpenMmapFileUsing(fd *os.File, sz int, writable bool) (*MmapFile, error) {
	return openMmapFileUsing(fd, sz, writable, false)
}

func openMmapFileUsing(fd *os.File, sz int, writable, growing bool) (*MmapFile, error) {
	filename := fd.Name()
	fi, err := fd.Stat()
	if err != nil {
		return nil, errors.Join(err, fmt.Errorf("cannot stat file: %s", filename))
	}

	var rerr error
	fileSize := fi.Size()
	if sz > 0 && fileSize == 0 {
		// If file is empty, make it sz long, with its blocks on the disk.
		reserve := int64(sz)
		if growing {
			reserve = min(reserve, reserveStep)
		}
		if err := errors.Join(allocate(fd, 0, reserve), extend(fd, int64(sz))); err != nil {
			return nil, errors.Join(err, fmt.Errorf("while allocating %d bytes for %s", sz, filename))
		}
		fileSize = int64(sz)
		rerr = NewFile
	}

	// fmt.Printf("Mmaping file: %s with writable: %v filesize: %d\n", fd.Name(), writable, fileSize)
	buf, err := Mmap(fd, writable, fileSize) // Mmap up to file size.
	if err != nil {
		return nil, errors.Join(err, fmt.Errorf("while mmapping %s with size: %d", fd.Name(), fileSize))
	}

	if fileSize == 0 {
		dir, _ := filepath.Split(filename)
		if err := SyncDir(dir); err != nil {
			return nil, err
		}
	}
	return &MmapFile{
		Data:     buf,
		Fd:       fd,
		growing:  growing && rerr == NewFile, //nolint:errorlint // set above
		reserved: min(fileSize, reserveStep),
	}, rerr
}

// Reserve makes sure that the blocks of the first end bytes are on the disk. The
// owner of a file of OpenGrowingFile calls it before it writes to Data: without
// it a write on a full disk ends the process.
func (m *MmapFile) Reserve(end int64) error {
	if end = min(end, int64(len(m.Data))); !m.growing || end <= m.reserved {
		return nil
	}
	to := min(end+reserveStep, int64(len(m.Data)))
	if err := allocate(m.Fd, m.reserved, to-m.reserved); err != nil {
		return fmt.Errorf("while reserving space for file: %s, error: %w", m.Fd.Name(), err)
	}
	m.reserved = to
	return nil
}

// OpenMmapFile opens an existing file or creates a new file. If the file is
// created, it would truncate the file to maxSz. In both cases, it would mmap
// the file to maxSz and returned it. In case the file is created, z.NewFile is
// returned.
func OpenMmapFile(filename string, flag int, maxSz int) (*MmapFile, error) {
	return openMmapFile(filename, flag, maxSz, false)
}

// OpenGrowingFile is OpenMmapFile for a file that fills up slowly, a log. One it
// creates is maxSz long too, but takes the space on the disk step by step, by
// calls of Reserve.
func OpenGrowingFile(filename string, flag int, maxSz int) (*MmapFile, error) {
	return openMmapFile(filename, flag, maxSz, true)
}

func openMmapFile(filename string, flag int, maxSz int, growing bool) (*MmapFile, error) {
	// fmt.Printf("opening file %s with flag: %v\n", filename, flag)
	fd, err := os.OpenFile(filename, flag, 0666)
	if err != nil {
		return nil, errors.Join(err, fmt.Errorf("unable to open: %s", filename))
	}
	fi, serr := fd.Stat()
	empty := serr == nil && fi.Size() == 0
	writable := true
	if flag == os.O_RDONLY {
		writable = false
	}
	m, err := openMmapFileUsing(fd, maxSz, writable, growing)
	if m == nil && writable {
		// Without this an empty file stays behind when there is no space, and the
		// next attempt to create it fails.
		cerr := fd.Close()
		if empty {
			return nil, errors.Join(err, cerr, os.Remove(filename))
		}
	}
	return m, err
}

type mmapReader struct {
	Data   []byte
	offset int
}

func (mr *mmapReader) Read(buf []byte) (int, error) {
	if mr.offset > len(mr.Data) {
		return 0, io.EOF
	}
	n := copy(buf, mr.Data[mr.offset:])
	mr.offset += n
	if n < len(buf) {
		return n, io.EOF
	}
	return n, nil
}

func (m *MmapFile) NewReader(offset int) io.Reader {
	return &mmapReader{
		Data:   m.Data,
		offset: offset,
	}
}

// Bytes returns data starting from offset off of size sz. If there's not enough data, it would
// return nil slice and io.EOF.
func (m *MmapFile) Bytes(off, sz int) ([]byte, error) {
	if len(m.Data[off:]) < sz {
		return nil, io.EOF
	}
	return m.Data[off : off+sz], nil
}

// Slice returns the slice at the given offset.
func (m *MmapFile) Slice(offset int) []byte {
	sz := binary.BigEndian.Uint32(m.Data[offset:])
	start := offset + 4
	next := start + int(sz)
	if next > len(m.Data) {
		return []byte{}
	}
	res := m.Data[start:next]
	return res
}

// AllocateSlice allocates a slice of the given size at the given offset.
func (m *MmapFile) AllocateSlice(sz, offset int) ([]byte, int, error) {
	start := offset + 4

	// If the file is too small, double its size or increase it by 1GB, whichever is smaller.
	if start+sz > len(m.Data) {
		const oneGB = 1 << 30
		growBy := len(m.Data)
		if growBy > oneGB {
			growBy = oneGB
		}
		if growBy < sz+4 {
			growBy = sz + 4
		}
		if err := m.Truncate(int64(len(m.Data) + growBy)); err != nil {
			return nil, 0, err
		}
	}

	binary.BigEndian.PutUint32(m.Data[offset:], uint32(sz))
	return m.Data[start : start+sz], start + sz, nil
}

func (m *MmapFile) Sync() error {
	if m == nil {
		return nil
	}
	return Msync(m.Data)
}

func (m *MmapFile) Delete() error {
	// Badger can set the m.Data directly, without setting any Fd. In that case, this should be a
	// NOOP.
	if m.Fd == nil {
		return nil
	}

	if err := Munmap(m.Data); err != nil {
		return fmt.Errorf("while munmap file: %s, error: %v\n", m.Fd.Name(), err)
	}
	m.Data = nil
	if err := m.Fd.Truncate(0); err != nil {
		return fmt.Errorf("while truncate file: %s, error: %v\n", m.Fd.Name(), err)
	}
	if err := m.Fd.Close(); err != nil {
		return fmt.Errorf("while close file: %s, error: %v\n", m.Fd.Name(), err)
	}
	return os.Remove(m.Fd.Name())
}

// Close would close the file. It would also truncate the file if maxSz >= 0.
func (m *MmapFile) Close(maxSz int64) error {
	// Badger can set the m.Data directly, without setting any Fd. In that case, this should be a
	// NOOP.
	if m.Fd == nil {
		return nil
	}
	if err := m.Sync(); err != nil {
		return fmt.Errorf("while sync file: %s, error: %v\n", m.Fd.Name(), err)
	}
	if err := Munmap(m.Data); err != nil {
		return fmt.Errorf("while munmap file: %s, error: %v\n", m.Fd.Name(), err)
	}
	if maxSz >= 0 {
		if err := m.Fd.Truncate(maxSz); err != nil {
			return fmt.Errorf("while truncate file: %s, error: %v\n", m.Fd.Name(), err)
		}
	}
	return m.Fd.Close()
}

func SyncDir(dir string) error {
	df, err := os.Open(dir)
	if err != nil {
		return errors.Join(err, fmt.Errorf("while opening %s", dir))
	}
	if err := df.Sync(); err != nil {
		return errors.Join(err, fmt.Errorf("while syncing %s", dir))
	}
	if err := df.Close(); err != nil {
		return errors.Join(err, fmt.Errorf("while closing %s", dir))
	}
	return nil
}
