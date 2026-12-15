package format

import (
	"bytes"
	"strings"
)

type Attribute struct {
	Type  Datatype
	Space Dataspace
	// Raw contains the original encoded elements. Strings resolves both
	// fixed storage and global heap references in row-major order.
	Raw     []byte
	Strings []string
}

func (r *reader) attribute(d *decoder, o *Object) {
	v, flags := d.uint(1), d.uint(1)
	if v < 1 || v > 3 || flags != 0 {
		d.fail("attribute version or shared fields", ErrUnsupported)
		return
	}
	nameLen, typeLen, spaceLen := d.uint(2), d.uint(2), d.uint(2)
	if v == 3 {
		d.take(1)
	}
	field := func(n uint64) decoder {
		part := d.sub(n)
		if v == 1 {
			d.take((8 - n%8) % 8)
		}
		return part
	}
	nameBlock := field(nameLen)
	name := nameBlock.cstring()
	d.absorb(nameBlock.err)
	d.Path = strings.TrimSuffix(d.Path, "/") + "/@" + name
	if _, exists := o.Attributes[name]; name == "" || exists {
		d.fail("attribute name", ErrInvalid)
	}
	typ, space := field(typeLen), field(spaceLen)
	a := Attribute{Type: typ.datatype(0), Space: space.space()}
	d.absorb(typ.err)
	d.absorb(space.err)
	if d.err != nil {
		return
	}
	if !a.Space.Null {
		n, err := ByteSize(a.Type.Size, a.Space.Shape, uint64(len(d.Data)))
		if err != nil {
			d.fail("attribute extent", err)
			return
		}
		a.Raw = d.take(uint64(n))
	}
	if a.Type.Class == "string" {
		for data := a.Raw; len(data) > 0; data = data[a.Type.Size:] {
			value := data[:a.Type.Size]
			if a.Type.Variable {
				ref := decoder{Cursor: Cursor{d.Path, d.Offset - uint64(len(data)), value}}
				n, addr, id := ref.uint(4), ref.uint(8), ref.uint(4)
				value = nil
				if n != 0 {
					value = r.heapValue(&ref, addr, id, n)
					d.absorb(ref.err)
					if d.err != nil {
						return
					}
				}
			}
			text, err := a.Type.text(value)
			if err != nil {
				d.fail("string padding", err)
				return
			}
			a.Strings = append(a.Strings, text)
		}
	}
	o.Attributes[name] = a
}

func (t Datatype) text(value []byte) (string, error) {
	switch t.Padding {
	case 0:
		value, _, _ = bytes.Cut(value, []byte{0})
	case 1:
		value = bytes.TrimRight(value, "\x00")
	case 2:
		value = bytes.TrimRight(value, " ")
	default:
		return "", ErrUnsupported
	}
	return string(value), nil
}

func (r *reader) heapValue(d *decoder, addr, id, n uint64) []byte {
	objects := r.heaps[addr]
	if objects == nil {
		h := r.block(d.Path, addr, 16)
		h.expect("GCOL\x01")
		h.take(3)
		size := h.uint(8)
		if size < 16 {
			h.fail("global heap extent", ErrInvalid)
		}
		if h.err != nil {
			d.absorb(h.err)
			return nil
		}
		h = r.block(d.Path, addr+16, size-16)
		objects = make(map[uint64][]byte)
		for h.err == nil && len(h.Data) >= 16 {
			idx := h.uint(2)
			if idx == 0 {
				break
			}
			h.take(6)
			length := h.uint(8)
			if _, dup := objects[idx]; dup {
				h.fail("duplicate global heap ID", ErrInvalid)
			}
			objects[idx] = h.take(length)
			h.take((8 - length%8) % 8)
		}
		if h.err != nil {
			d.absorb(h.err)
			return nil
		}
		r.heaps[addr] = objects
	}
	value := objects[id]
	if uint64(len(value)) != n {
		d.fail("global heap value", ErrInvalid)
		return nil
	}
	if n > r.remaining {
		d.fail("string budget", ErrLimit)
		return nil
	}
	r.remaining -= n
	return value
}
