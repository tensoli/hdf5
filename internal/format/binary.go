// Package format provides bounded binary operations for HDF5 metadata.
// Numerical dataset payloads have their own datatype-specific byte order.
package format

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

var (
	ErrInvalid     = errors.New("invalid HDF5 metadata")
	ErrUnsupported = errors.New("unsupported HDF5 encoding")
	ErrLimit       = errors.New("HDF5 size limit exceeded")
	ErrChecksum    = errors.New("HDF5 metadata checksum mismatch")
)

// Error points to the start of the failed field, in absolute file bytes.
type Error struct {
	Path   string
	Offset uint64
	Op     string
	Err    error
}

func (e *Error) Error() string {
	return fmt.Sprintf("hdf5: %s at %#x: %s: %v", e.Path, e.Offset, e.Op, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// Source is a fixed view of a file. Limit bounds each metadata block read.
type Source struct {
	Reader io.ReaderAt
	Size   uint64
	Limit  uint64
}

// Read checks both the file range and allocation before touching the reader.
func (s Source) Read(path string, offset, size uint64) ([]byte, error) {
	fail := func(err error) ([]byte, error) {
		return nil, &Error{path, offset, "read block", err}
	}
	if offset > s.Size || size > s.Size-offset {
		return fail(io.ErrUnexpectedEOF)
	}
	if size > s.Limit || size > math.MaxInt || offset > math.MaxInt64 || size > math.MaxInt64-offset {
		return fail(ErrLimit)
	}
	if size == 0 {
		return nil, nil
	}
	buf := make([]byte, int(size))
	n, err := s.Reader.ReadAt(buf, int64(offset))
	if n != len(buf) {
		if err == nil || err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return fail(err)
	}
	// ReaderAt may return EOF with a complete read ending at the file boundary.
	if err != nil && err != io.EOF {
		return fail(err)
	}
	return buf, nil
}

// ByteSize returns the allocation size for a simple or scalar dataspace.
// A null dataspace is distinct from a scalar and is handled by its caller.
func ByteSize(width uint64, shape []uint64, limit uint64) (int, error) {
	if width == 0 {
		return 0, ErrInvalid
	}
	for _, dim := range shape {
		if dim == 0 {
			return 0, nil
		}
	}
	limit = min(limit, math.MaxInt)
	n := width
	if n > limit {
		return 0, ErrLimit
	}
	for _, dim := range shape {
		if dim > limit/n {
			return 0, ErrLimit
		}
		n *= dim
	}
	return int(n), nil
}

// Cursor decodes consecutive fields of a bounded block. Failed reads do
// not consume data. Offset is the absolute position of the next field.
type Cursor struct {
	Path   string
	Offset uint64
	Data   []byte
}

func (c *Cursor) Take(n uint64) ([]byte, error) {
	if n > uint64(len(c.Data)) || n > math.MaxUint64-c.Offset {
		return nil, &Error{c.Path, c.Offset, "decode field", io.ErrUnexpectedEOF}
	}
	p := c.Data[:n:n]
	c.Data = c.Data[n:]
	c.Offset += n
	return p, nil
}

// Uint also handles packed fields whose width is not a power of two.
func (c *Cursor) Uint(width int) (uint64, error) {
	if width < 1 || width > 8 {
		return 0, &Error{c.Path, c.Offset, fmt.Sprintf("integer width %d", width), ErrUnsupported}
	}
	b, err := c.Take(uint64(width))
	if err != nil {
		return 0, err
	}
	var buf [8]byte
	copy(buf[:], b)
	return binary.LittleEndian.Uint64(buf[:]), nil
}

// AppendUint leaves dst unchanged if v cannot be encoded without truncation.
func AppendUint(dst []byte, width int, v uint64) ([]byte, error) {
	if width < 1 || width > 8 {
		return dst, fmt.Errorf("%w: integer width %d", ErrUnsupported, width)
	}
	if v>>(8*width) != 0 {
		return dst, fmt.Errorf("%w: %d exceeds %d bytes", ErrInvalid, v, width)
	}
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], v)
	return append(dst, buf[:width]...), nil
}

// Undefined is the in-memory marker for an absent address. The same bit
// pattern in a length field is left to the enclosing message to interpret.
const Undefined = math.MaxUint64

func (c *Cursor) Address(width int) (uint64, error) {
	v, err := c.Uint(width)
	if err != nil {
		return 0, err
	}
	if v == uint64(1)<<(8*width)-1 {
		return Undefined, nil
	}
	return v, nil
}

func AppendAddress(dst []byte, width int, addr uint64) ([]byte, error) {
	if width < 1 || width > 8 {
		return dst, ErrUnsupported
	}
	marker := uint64(1)<<(8*width) - 1
	if addr == Undefined {
		addr = marker
	} else if addr == marker {
		return dst, ErrInvalid
	}
	return AppendUint(dst, width, addr)
}
