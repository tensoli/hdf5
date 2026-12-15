package format

import (
	"fmt"
	"slices"
)

type chunkRef struct{ addr, size, mask uint64 }

type chunkReader struct {
	r                  *reader
	path               string
	ds                 *Dataset
	size               int
	fixedEntries       *decoder
	firstEntry         uint64
	kind, width, count uint64
}

func (c *chunkReader) load(start []uint64) ([]byte, error) {
	ds := c.ds
	ref := chunkRef{ds.Address, uint64(c.size), 0}
	var err error
	switch ds.Index {
	case "btree-v1":
		ref, err = c.tree(start)
	case "single":
		for _, x := range start {
			if x != 0 {
				return nil, ErrInvalid
			}
		}
		if ds.ChunkFlags&2 != 0 {
			ref.size, ref.mask = ds.Size, ds.SingleFilterMask
		}
	case "fixed-array", "extensible-array", "implicit":
		var index uint64
		for i, x := range start {
			extent := ds.Space.Max[i]
			if extent == Undefined && i != 0 {
				return nil, ErrUnsupported
			}
			stride := (extent-1)/ds.Chunks[i] + 1
			slot := x / ds.Chunks[i]
			if stride == 0 || index > (Undefined-slot)/stride {
				return nil, ErrLimit
			}
			index = index*stride + slot
		}
		switch ds.Index {
		case "fixed-array":
			ref, err = c.fixed(index)
		case "extensible-array":
			ref, err = c.extensible(index)
		case "implicit":
			if index > (Undefined-1-ref.addr)/ref.size {
				return nil, ErrLimit
			}
			ref.addr += index * ref.size
		}
	default:
		return nil, fmt.Errorf("%w: index %s", ErrUnsupported, ds.Index)
	}
	if err != nil {
		return nil, err
	}
	if ref.addr == Undefined {
		return nil, nil // Synthesize only the selected bytes.
	}
	b := c.r.block(c.path, ref.addr, ref.size)
	if b.err != nil {
		return nil, b.err
	}
	data, err := unfilter(b.Data, ds, ref.mask, c.size, c.r.Limit)
	if err != nil {
		return nil, &Error{c.path, b.Offset, "decode chunk", err}
	}
	return data, nil
}

// Find the largest lower bound at each B-tree level. The extra final
// coordinate in v1 keys is a byte offset within an element (always zero).
func (c chunkReader) tree(start []uint64) (chunkRef, error) {
	addr := c.ds.Address
	for parent := uint64(32); ; {
		h := c.r.block(c.path, addr, 24)
		h.expect("TREE\x01")
		level, n := h.uint(1), h.uint(2)
		if level >= parent || n == 0 {
			h.fail("chunk tree level or count", ErrInvalid)
		}
		if h.err != nil {
			return chunkRef{}, h.err
		}
		width := uint64(24 + 8*len(start))
		d := c.r.block(c.path, addr+24, n*width)
		if d.err != nil {
			return chunkRef{}, d.err
		}
		coords := make([]uint64, len(start))
		var ref chunkRef
		found, exact := false, false
		for range n {
			size, mask := d.uint(4), d.uint(4)
			for i := range coords {
				coords[i] = d.uint(8)
			}
			if d.uint(8) != 0 {
				d.fail("chunk key byte offset", ErrInvalid)
			}
			next := d.uint(8)
			if next == Undefined {
				d.fail("chunk tree address", ErrInvalid)
			}
			if d.err != nil {
				return chunkRef{}, d.err
			}
			cmp := slices.Compare(coords, start)
			if cmp > 0 {
				break
			}
			ref = chunkRef{next, size, mask}
			found, exact = true, cmp == 0
			if exact {
				break
			}
		}
		if !found || level == 0 && !exact {
			return chunkRef{addr: Undefined}, nil
		}
		if level == 0 {
			return ref, nil
		}
		parent, addr = level, ref.addr
	}
}

func (c chunkReader) entry(d *decoder, kind, width uint64) (chunkRef, error) {
	if d.err != nil {
		return chunkRef{}, d.err
	}
	ref := chunkRef{addr: d.uint(8), size: uint64(c.size)}
	switch {
	case kind == 0 && width == 8:
	case kind == 1 && width > 12 && width <= 20:
		ref.size = d.uint(int(width - 12))
		ref.mask = d.uint(4)
	default:
		d.fail("array index entry", ErrUnsupported)
	}
	return ref, d.err
}

func (c *chunkReader) fixed(i uint64) (chunkRef, error) {
	if c.fixedEntries == nil {
		if err := c.openFixed(); err != nil {
			return chunkRef{}, err
		}
	}
	d := *c.fixedEntries
	if i >= c.count {
		d.fail("fixed array index", ErrInvalid)
		return chunkRef{}, d.err
	}
	if d.Data == nil {
		return chunkRef{addr: Undefined}, nil
	}
	d.take(i * c.width)
	return c.entry(&d, c.kind, c.width)
}

func (c *chunkReader) openFixed() error {
	h := c.r.block(c.path, c.ds.Address, 28)
	h.checksum()
	h.expect("FAHD\x00")
	kind, width, pageBits := h.uint(1), h.uint(1), h.uint(1)
	n, addr := h.uint(8), h.uint(8)
	if n == 0 || width < 8 || width > 20 {
		h.fail("fixed array index", ErrInvalid)
	}
	if pageBits > 32 || n > uint64(1)<<pageBits {
		h.fail("paged fixed array", ErrUnsupported)
	}
	if h.err != nil {
		return h.err
	}
	if addr == Undefined {
		c.fixedEntries, c.count = &decoder{}, n
		return nil
	}
	d := c.r.block(c.path, addr, 18+width*n)
	d.checksum()
	d.expect("FADB\x00")
	if d.uint(1) != kind || d.uint(8) != c.ds.Address {
		d.fail("fixed array owner", ErrInvalid)
	}
	if d.err != nil {
		return d.err
	}
	c.fixedEntries, c.kind, c.width, c.count = &d, kind, width, n
	return nil
}

// Default HDF5 extensible arrays contain four inline entries followed
// by six directly addressed blocks, then indirect superblocks.
func (c *chunkReader) extensible(i uint64) (chunkRef, error) {
	if c.fixedEntries != nil && i >= c.firstEntry && i-c.firstEntry < c.count {
		d := *c.fixedEntries
		d.take((i - c.firstEntry) * c.width)
		return c.entry(&d, c.kind, c.width)
	}
	index := i
	h := c.r.block(c.path, c.ds.Address, 72)
	h.checksum()
	h.expect("EAHD\x00")
	kind, width := h.uint(1), h.uint(1)
	params := h.take(5)
	sizes, pointers := defaultSizes, uint64(31)
	if slices.Equal(params, []byte{32, 4, 64, 32, 11}) {
		sizes, pointers = directSizes, 79
	} else if !slices.Equal(params, []byte{32, 4, 16, 4, 10}) {
		h.fail("extensible array parameters", ErrUnsupported)
	}
	h.take(32)
	total := h.uint(8)
	h.take(8)
	addr := h.uint(8)
	if h.err != nil {
		return chunkRef{}, h.err
	}
	if i >= total {
		return chunkRef{addr: Undefined}, nil
	}
	d := c.r.block(c.path, addr, 18+4*width+pointers*8)
	d.checksum()
	d.expect("EAIB\x00")
	if d.uint(1) != kind || d.uint(8) != c.ds.Address {
		d.fail("extensible array owner", ErrInvalid)
	}
	if d.err != nil {
		return chunkRef{}, d.err
	}
	if i < 4 {
		d.take(i * width)
		return c.entry(&d, kind, width)
	}
	d.take(4 * width)
	i -= 4
	for _, size := range sizes {
		n := uint64(size)
		next := d.uint(8)
		if i < n {
			if next == Undefined {
				return chunkRef{addr: Undefined}, nil
			}
			b := c.r.block(c.path, next, 22+n*width)
			b.checksum()
			b.expect("EADB\x00")
			if b.uint(1) != kind || b.uint(8) != c.ds.Address {
				b.fail("extensible data block owner", ErrInvalid)
			}
			b.take(4)
			if b.err != nil {
				return chunkRef{}, b.err
			}
			cache := b
			c.fixedEntries = &cache
			c.firstEntry, c.count, c.kind, c.width = index-i, min(n, total-(index-i)), kind, width
			b.take(i * width)
			return c.entry(&b, kind, width)
		}
		i -= n
	}
	return chunkRef{}, fmt.Errorf("%w: indirect extensible array", ErrUnsupported)
}
