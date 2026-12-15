package format

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// unfilter reverses the dataset pipeline for one stored chunk. An optional
// filter can be skipped independently for each chunk by its mask bit.
func unfilter(p []byte, ds *Dataset, mask uint64, want int, limit uint64) ([]byte, error) {
	if mask>>len(ds.Filters) != 0 {
		return nil, ErrInvalid
	}
	for i := len(ds.Filters) - 1; i >= 0; i-- {
		if mask&(1<<i) != 0 {
			continue
		}
		f := ds.Filters[i]
		switch f.ID {
		case 1:
			z, err := zlib.NewReader(bytes.NewReader(p))
			if err != nil {
				return nil, err
			}
			// Scale-offset can expand a small chunk; don't assume the
			// intermediate buffer is the final uncompressed size.
			bound := min(limit, uint64(want)+256, math.MaxInt64-1)
			p, err = io.ReadAll(io.LimitReader(z, int64(bound)+1))
			closeErr := z.Close()
			if err != nil {
				return nil, err
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if uint64(len(p)) > bound {
				return nil, ErrLimit
			}
		case 2:
			if len(f.Parameters) != 1 || f.Parameters[0] == 0 {
				return nil, ErrInvalid
			}
			width := int(f.Parameters[0])
			if width <= 0 {
				return nil, ErrLimit
			}
			if width > len(p) {
				continue
			}
			rows := len(p) / width
			dst := make([]byte, len(p))
			for j := range width {
				for k := range rows {
					dst[k*width+j] = p[j*rows+k]
				}
			}
			copy(dst[rows*width:], p[rows*width:])
			p = dst
		case 3:
			if len(p) < 4 {
				return nil, io.ErrUnexpectedEOF
			}
			n := len(p) - 4
			if binary.LittleEndian.Uint32(p[n:]) != fletcher32(p[:n]) {
				return nil, ErrChecksum
			}
			p = p[:n]
		case 6:
			var err error
			p, err = decimalFloats(p, f.Parameters, ds.Type, want)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("%w: filter %d", ErrUnsupported, f.ID)
		}
	}
	if len(p) != want {
		return nil, fmt.Errorf("%w: decoded %d bytes, expected %d", ErrInvalid, len(p), want)
	}
	return p, nil
}

func fletcher32(p []byte) uint32 {
	var a, b uint32
	for len(p) > 0 {
		word := uint32(p[0]) << 8
		if len(p) > 1 {
			word |= uint32(p[1])
		}
		a += word
		a = (a & 0xffff) + (a >> 16)
		b += a
		b = (b & 0xffff) + (b >> 16)
		p = p[min(2, len(p)):]
	}
	return b<<16 | a
}

// TUP uses H5Z_SO_FLOAT_DSCALE on little-endian doubles. The 21-byte
// prefix stores the bit width and the chunk minimum. Packed deltas are
// MSB-first; all ones denotes the fill value when one is defined.
func decimalFloats(p []byte, params []uint32, dt Datatype, want int) ([]byte, error) {
	if len(params) < 10 || params[0] != 0 || params[1] > 308 || params[3] != 1 || params[4] != 8 || params[6] != 0 ||
		dt.Class != "float" || dt.Size != 8 || dt.BigEndian {
		return nil, ErrUnsupported
	}
	if len(p) < 21 || p[4] != 8 || uint64(params[2])*8 != uint64(want) {
		return nil, ErrInvalid
	}
	width := uint64(binary.LittleEndian.Uint32(p))
	base := math.Float64frombits(binary.LittleEndian.Uint64(p[5:]))
	p = p[21:]
	if width == 64 && len(p) == want {
		return p, nil
	}
	if width >= 64 || width*uint64(params[2]) > uint64(len(p))*8 {
		return nil, ErrInvalid
	}
	fill := uint64(params[8]) | uint64(params[9])<<32
	scale := math.Pow10(int(params[1]))
	dst := make([]byte, want)
	var pos uint64
	for i := 0; i < want; i += 8 {
		var delta uint64
		for left := width; left > 0; {
			bits := min(left, 8-pos%8)
			delta = delta<<bits | uint64(p[pos/8]>>(8-pos%8-bits))&((1<<bits)-1)
			pos += bits
			left -= bits
		}
		value := math.Float64bits(float64(delta)/scale + base)
		if width > 0 && params[7] != 0 && delta == (uint64(1)<<width)-1 {
			value = fill
		}
		binary.LittleEndian.PutUint64(dst[i:], value)
	}
	return dst, nil
}
