package format

import (
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
)

// Checksum is Bob Jenkins' lookup3 hashlittle with initial value zero,
// used by HDF5 for metadata. It is distinct from dataset filter checksums.
func Checksum(p []byte) uint32 {
	a := uint32(0xdeadbeef) + uint32(len(p))
	b, c := a, a
	// A final full 12-byte block uses finalization, not the mixing loop.
	for len(p) > 12 {
		a += binary.LittleEndian.Uint32(p)
		b += binary.LittleEndian.Uint32(p[4:])
		c += binary.LittleEndian.Uint32(p[8:])
		a = (a - c) ^ bits.RotateLeft32(c, 4)
		c += b
		b = (b - a) ^ bits.RotateLeft32(a, 6)
		a += c
		c = (c - b) ^ bits.RotateLeft32(b, 8)
		b += a
		a = (a - c) ^ bits.RotateLeft32(c, 16)
		c += b
		b = (b - a) ^ bits.RotateLeft32(a, 19)
		a += c
		c = (c - b) ^ bits.RotateLeft32(b, 4)
		b += a
		p = p[12:]
	}
	if len(p) == 0 {
		return c
	}
	var tail [12]byte
	copy(tail[:], p)
	a += binary.LittleEndian.Uint32(tail[:])
	b += binary.LittleEndian.Uint32(tail[4:])
	c += binary.LittleEndian.Uint32(tail[8:])
	c = (c ^ b) - bits.RotateLeft32(b, 14)
	a = (a ^ c) - bits.RotateLeft32(c, 11)
	b = (b ^ a) - bits.RotateLeft32(a, 25)
	c = (c ^ b) - bits.RotateLeft32(b, 16)
	a = (a ^ c) - bits.RotateLeft32(c, 4)
	b = (b ^ a) - bits.RotateLeft32(a, 14)
	return (c ^ b) - bits.RotateLeft32(b, 24)
}

// VerifyChecksum checks a block including its trailing little-endian checksum.
// It does not advance the cursor.
func (c *Cursor) VerifyChecksum() error {
	n := len(c.Data) - 4
	if n < 0 {
		return &Error{c.Path, c.Offset, "read checksum", io.ErrUnexpectedEOF}
	}
	if uint64(n) > ^uint64(0)-c.Offset {
		return &Error{c.Path, c.Offset, "checksum position", ErrInvalid}
	}
	stored := binary.LittleEndian.Uint32(c.Data[n:])
	if got := Checksum(c.Data[:n]); got != stored {
		return &Error{c.Path, c.Offset + uint64(n), "verify checksum",
			fmt.Errorf("%w: stored %#08x, computed %#08x", ErrChecksum, stored, got)}
	}
	return nil
}
