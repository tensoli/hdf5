package format

import (
	"bytes"
	"math/bits"
)

type Dataspace struct {
	Null       bool
	Shape, Max []uint64
}

type Datatype struct {
	Committed                 string // first hard-link path of a named type; empty for inline types
	Tag                       string // opaque type tag without alignment padding
	Class                     string
	Size                      uint64
	BigEndian, Variable, UTF8 bool
	Padding                   uint64
	Base                      *Datatype
	Fields                    []Field
	Shape                     []uint64
	Members                   map[string]uint64
}

type Field struct {
	Name   string
	Offset uint64
	Type   Datatype
}

type Dataset struct {
	Type                         Datatype
	Space                        Dataspace
	Layout, Index                string
	LayoutVersion                uint64
	Address, Size                uint64 // data or index address; stored bytes for compact/contiguous
	ChunkElementSize             uint64
	ChunkFlags, SingleFilterMask uint64
	IndexParameters              []byte
	Chunks                       []uint64
	Filters                      []Filter
	Compact                      []byte
}

type Filter struct {
	ID, Flags  uint64
	Name       string
	Parameters []uint32
}

func (d *decoder) dimensions(rank uint64, width int) []uint64 {
	if rank > 32 {
		d.fail("rank", ErrLimit)
		return nil
	}
	dims := make([]uint64, rank)
	for i := range dims {
		dims[i] = d.uint(width)
	}
	return dims
}

func (d *decoder) space() Dataspace {
	v, rank, flags, kind := d.uint(1), d.uint(1), d.uint(1), d.uint(1)
	if v == 1 {
		d.take(4)
		if rank > 0 {
			kind = 1
		}
	} else if v != 2 {
		d.fail("dataspace version", ErrUnsupported)
	}
	if flags&^1 != 0 {
		d.fail("dataspace flags", ErrUnsupported)
	}
	if kind > 2 || kind != 1 && rank != 0 {
		d.fail("dataspace kind", ErrInvalid)
	}
	s := Dataspace{Null: kind == 2, Shape: d.dimensions(rank, 8)}
	s.Max = s.Shape
	if flags&1 != 0 {
		s.Max = d.dimensions(rank, 8)
		for i, n := range s.Shape {
			if n > s.Max[i] {
				d.fail("dimension exceeds maximum", ErrInvalid)
			}
		}
	}
	return s
}

func (d *decoder) datatype(depth int) Datatype {
	if depth > 32 {
		d.fail("datatype nesting", ErrLimit)
		return Datatype{}
	}
	code, flags, size := d.uint(1), d.uint(3), d.uint(4)
	v := code >> 4
	// HDF5 2.3 also emits v5 for repacked compound records. The
	// producer fields retain the v3 packed name/offset representation.
	if v < 1 || (v > 4 && !(v == 5 && code&15 == 6)) {
		d.fail("datatype version", ErrUnsupported)
	}
	if size == 0 {
		d.fail("datatype width", ErrInvalid)
	}
	t := Datatype{Size: size}
	switch code & 15 {
	case 0, 1, 4:
		t.BigEndian = flags&1 != 0
		t.Class = "uint"
		if flags&8 != 0 {
			t.Class = "int"
		}
		if code&15 == 4 {
			t.Class = "bitfield"
		}
		if d.uint(2) != 0 || d.uint(2) != 8*size || size > 8 {
			d.fail("numeric precision", ErrUnsupported)
		}
		if code&15 == 1 {
			t.Class = "float"
			exp, eb, mant, mb, bias := d.uint(1), d.uint(1), d.uint(1), d.uint(1), d.uint(4)
			if mant != 0 || mb != exp || exp+eb+1 != 8*size || flags>>8&255 != size*8-1 ||
				!(size == 2 && eb == 5 && bias == 15 || size == 4 && eb == 8 && bias == 127 || size == 8 && eb == 11 && bias == 1023) {
				d.fail("non-IEEE float", ErrUnsupported)
			}
		}
	case 3:
		t.Class = "string"
		t.Padding = flags & 15
		t.UTF8 = flags&16 != 0
	case 5:
		t.Class = "opaque"
		if flags > MaxOpaqueTag || flags%8 != 0 {
			d.fail("opaque tag length", ErrInvalid)
			break
		}
		tag := bytes.TrimRight(d.take(flags), "\x00")
		if bytes.IndexByte(tag, 0) >= 0 {
			d.fail("opaque tag padding", ErrInvalid)
		}
		t.Tag = string(tag)
	case 6:
		t.Class = "compound"
		if v < 3 {
			d.fail("legacy compound", ErrUnsupported)
		}
		for range flags & 65535 {
			name := d.cstring()
			off := d.uint((bits.Len64(size) + 7) / 8)
			member := d.datatype(depth + 1)
			if off > size || member.Size > size-off {
				d.fail("compound field extent", ErrInvalid)
			}
			if d.err != nil {
				break
			}
			t.Fields = append(t.Fields, Field{name, off, member})
		}
	case 7:
		if flags != 0 || size != 8 {
			d.fail("non-object reference", ErrUnsupported)
		}
		t.Class = "reference"
	case 8:
		t.Class = "enum"
		base := d.datatype(depth + 1)
		t.Base = &base
		if base.Size != size || size > 8 || base.Class != "uint" && base.Class != "int" {
			d.fail("enum base", ErrInvalid)
		}
		var names []string
		for range flags & 65535 {
			name := d.cstring()
			if v < 3 {
				d.take(uint64((7 - len(name)) & 7))
			}
			if d.err != nil {
				break
			}
			names = append(names, name)
		}
		t.Members = make(map[string]uint64)
		for _, name := range names {
			raw := d.uint(int(size))
			if base.BigEndian {
				raw = bits.ReverseBytes64(raw) >> (64 - 8*size)
			}
			t.Members[name] = raw
		}
	case 9:
		t.Class = "vlen"
		if size != 16 {
			d.fail("variable-length descriptor", ErrUnsupported)
		}
		if flags&15 == 1 {
			t.Class = "string"
			t.Variable = true
			t.Padding = flags >> 4 & 15
			t.UTF8 = flags&256 != 0
		} else if flags&15 != 0 {
			d.fail("variable-length class", ErrUnsupported)
		}
		base := d.datatype(depth + 1)
		t.Base = &base
	case 10:
		t.Class = "array"
		rank := d.uint(1)
		if v < 3 {
			d.take(3)
		}
		t.Shape = d.dimensions(rank, 4)
		if v < 3 {
			d.take(rank * 4)
		}
		base := d.datatype(depth + 1)
		t.Base = &base
		n, err := ByteSize(base.Size, t.Shape, size)
		if err != nil || uint64(n) != size {
			d.fail("array datatype extent", ErrInvalid)
		}
	default:
		d.fail("datatype class", ErrUnsupported)
	}
	return t
}

func (ds *Dataset) message(d *decoder, id uint64) {
	switch id {
	case 1:
		ds.Space = d.space()
	case 3:
		ds.Type = d.datatype(0)
	case 8:
		ds.layout(d)
	case 11:
		ds.pipeline(d)
	}
}

func (ds *Dataset) layout(d *decoder) {
	v, kind := d.uint(1), d.uint(1)
	ds.LayoutVersion = v
	if v != 3 && v != 4 && !(v == 5 && kind == 2) {
		d.fail("layout version", ErrUnsupported)
		return
	}
	switch kind {
	case 0:
		ds.Layout = "compact"
		ds.Size = d.uint(2)
		ds.Compact = d.take(ds.Size)
	case 1:
		ds.Layout = "contiguous"
		ds.Address = d.uint(8)
		ds.Size = d.uint(8)
	case 2:
		ds.Layout = "chunked"
		if v == 3 {
			ds.Index = "btree-v1"
			rank := d.uint(1)
			ds.Address = d.uint(8)
			ds.Chunks = d.dimensions(rank-1, 4)
			ds.ChunkElementSize = d.uint(4)
			return
		}
		flags, rank, width := d.uint(1), d.uint(1), d.uint(1)
		ds.ChunkFlags = flags
		ds.Chunks = d.dimensions(rank-1, int(width))
		ds.ChunkElementSize = d.uint(int(width))
		switch d.uint(1) {
		case 1:
			ds.Index = "single"
			if flags&2 != 0 {
				ds.Size = d.uint(8)
				ds.SingleFilterMask = d.uint(4)
			}
		case 2:
			ds.Index = "implicit"
		case 3:
			ds.Index = "fixed-array"
			ds.IndexParameters = d.take(1)
		case 4:
			ds.Index = "extensible-array"
			ds.IndexParameters = d.take(5)
		case 5:
			ds.Index = "btree-v2"
			ds.IndexParameters = d.take(6)
		default:
			d.fail("chunk index", ErrUnsupported)
		}
		ds.Address = d.uint(8)
	default:
		d.fail("layout class", ErrUnsupported)
	}
}

func (ds *Dataset) validate() error {
	if ds.Layout != "chunked" {
		if len(ds.Filters) > 0 {
			return ErrInvalid
		}
		return nil
	}
	if len(ds.Chunks) != len(ds.Space.Shape) || ds.ChunkElementSize != ds.Type.Size {
		return ErrInvalid
	}
	for _, n := range ds.Chunks {
		if n == 0 {
			return ErrInvalid
		}
	}
	return nil
}

func (ds *Dataset) pipeline(d *decoder) {
	v, n := d.uint(1), d.uint(1)
	if v == 1 {
		d.take(6)
	} else if v != 2 {
		d.fail("filter version", ErrUnsupported)
	}
	if n > 32 {
		d.fail("filter count", ErrInvalid)
		return
	}
	for range n {
		f := Filter{ID: d.uint(2)}
		var length uint64
		if v == 1 || f.ID >= 256 {
			length = d.uint(2)
		}
		f.Flags = d.uint(2)
		count := d.uint(2)
		f.Name = string(bytes.TrimRight(d.take(length), "\x00"))
		if count > uint64(len(d.Data))/4 {
			d.fail("filter parameters", ErrInvalid)
		}
		if d.err != nil {
			return
		}
		f.Parameters = make([]uint32, count)
		for i := range f.Parameters {
			f.Parameters[i] = uint32(d.uint(4))
		}
		if v == 1 && count%2 != 0 {
			d.take(4)
		}
		ds.Filters = append(ds.Filters, f)
	}
}
