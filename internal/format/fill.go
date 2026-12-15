package format

import "bytes"

// Fill bytes are already encoded in the dataset datatype's byte order.
// A nil value means the default all-zero element, unless fill is disabled.
type fillValue struct {
	value    []byte
	disabled bool
}

// ExplicitFill exposes the read-only encoded fill for metadata inspection.
func (m *Metadata) ExplicitFill(ds *Dataset) []byte { return m.fills[ds].value }

func decodeFill(d *decoder, legacy bool) fillValue {
	var f fillValue
	if !legacy {
		switch d.uint(1) {
		case 1, 2:
			alloc, when, defined := d.uint(1), d.uint(1), d.uint(1)
			if alloc > 3 || when > 2 || defined > 1 {
				d.fail("fill parameters", ErrInvalid)
			}
			f.disabled = when == 1 || defined == 0
			if defined == 0 {
				return f
			}
		case 3:
			flags := d.uint(1)
			if flags&0xc0 != 0 || flags&12 == 12 || flags&48 == 48 {
				d.fail("fill flags", ErrInvalid)
			}
			f.disabled = flags&4 != 0 || flags&16 != 0
			if flags&32 == 0 {
				return f
			}
			if len(d.Data) < 4 {
				d.fail("fill length", ErrInvalid)
				return f
			}
		default:
			d.fail("fill version", ErrUnsupported)
			return f
		}
	}
	n := d.uint(4)
	if n > 0 {
		f.value = d.take(n)
	}
	return f
}

func repeatFill(dst, element []byte) {
	if len(element) == 0 {
		clear(dst)
		return
	}
	for n := copy(dst, element); n < len(dst); {
		n += copy(dst[n:], dst[:n])
	}
}

func (r *reader) fillData(ds *Dataset, dst []byte) error {
	f := r.fills[ds]
	if f.disabled {
		return ErrUnsupported
	}
	if uint64(len(dst)) > r.remaining {
		return ErrLimit
	}
	r.remaining -= uint64(len(dst))
	repeatFill(dst, f.value)
	return nil
}

// Compare before filtering. Numeric equality would lose signed zeros and
// cannot distinguish different NaN payloads.
func allFill(data, element []byte) bool {
	if len(element) == 0 {
		for _, b := range data {
			if b != 0 {
				return false
			}
		}
		return true
	}
	return len(data) >= len(element) && bytes.Equal(data[:len(element)], element) && bytes.Equal(data[len(element):], data[:len(data)-len(element)])
}
