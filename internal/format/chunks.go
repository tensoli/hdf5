package format

import (
	"fmt"
	"math/bits"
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
	pages              *arrayPages
	treeIndex          *chunkTree
	arrayBlocks        map[uint64]decoder
	retained           uint64
}

func (c *chunkReader) locate(start []uint64) (chunkRef, error) {
	ds := c.ds
	ref := chunkRef{ds.Address, uint64(c.size), 0}
	var err error
	switch ds.Index {
	case "btree-v1":
		ref, err = c.tree(start)
	case "btree-v2":
		ref, err = c.treeV2(start)
	case "single":
		for _, x := range start {
			if x != 0 {
				return chunkRef{}, ErrInvalid
			}
		}
		if ds.ChunkFlags&2 != 0 {
			ref.size, ref.mask = ds.Size, ds.SingleFilterMask
		}
	case "fixed-array", "extensible-array", "implicit":
		var index uint64
		// Extensible arrays move the growing coordinate to the front.
		growing := -1
		if ds.Index == "extensible-array" {
			growing = slices.Index(ds.Space.Max, uint64(Undefined))
			if growing < 0 {
				return chunkRef{}, ErrInvalid
			}
			index = start[growing] / ds.Chunks[growing]
		}
		for i, x := range start {
			if i == growing {
				continue
			}
			extent := ds.Space.Max[i]
			if extent == Undefined {
				return chunkRef{}, ErrUnsupported
			}
			stride := (extent-1)/ds.Chunks[i] + 1
			slot := x / ds.Chunks[i]
			if stride == 0 || index > (Undefined-slot)/stride {
				return chunkRef{}, ErrLimit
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
				return chunkRef{}, ErrLimit
			}
			ref.addr += index * ref.size
		}
	default:
		return chunkRef{}, fmt.Errorf("%w: index %s", ErrUnsupported, ds.Index)
	}
	return ref, err
}

func (c *chunkReader) load(start []uint64) ([]byte, error) {
	ds := c.ds
	ref, err := c.locate(start)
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
	if c.pages != nil {
		p := c.pages
		if i >= p.count {
			return chunkRef{}, &Error{c.path, c.r.Base + c.ds.Address, "fixed array index", ErrInvalid}
		}
		if i < c.firstEntry || i-c.firstEntry >= c.count {
			page := i / p.size
			if !bitSet(p.bitmap, page) {
				return chunkRef{addr: Undefined}, nil
			}
			first := page * p.size
			if err := c.loadPage(p.addr, page, p.size, first, min(p.size, p.count-first)); err != nil {
				return chunkRef{}, err
			}
		}
		i -= c.firstEntry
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
	if pageBits > 32 || pageBits == 0 {
		h.fail("fixed array page size", ErrUnsupported)
	}
	if h.err != nil {
		return h.err
	}
	if addr == Undefined {
		c.fixedEntries, c.count = &decoder{}, n
		return nil
	}
	pageSize := uint64(1) << pageBits
	size := 18 + width*min(n, pageSize)
	if n > pageSize {
		size = 18 + (n-1)/pageSize/8 + 1
	}
	d := c.r.block(c.path, addr, size)
	d.checksum()
	d.expect("FADB\x00")
	if d.uint(1) != kind || d.uint(8) != c.ds.Address {
		d.fail("fixed array owner", ErrInvalid)
	}
	if d.err != nil {
		return d.err
	}
	c.fixedEntries, c.kind, c.width, c.count = &d, kind, width, n
	if n > pageSize {
		c.pages = &arrayPages{addr + size, pageSize, n, d.Data}
		c.count = 0
	}
	return nil
}

type arrayPages struct {
	addr, size, count uint64
	bitmap            []byte
}

func bitSet(bitmap []byte, i uint64) bool { return bitmap[i/8]&(0x80>>(i%8)) != 0 }
func setBit(bitmap []byte, i uint64)      { bitmap[i/8] |= 0x80 >> (i % 8) }

// Non-leading unlimited axes interleave several blocks in row-major reads.
// Reuse verified bytes for this selection only, capped independently of the
// number of chunks. Return a copy so each caller advances its own cursor.
func (c *chunkReader) arrayBlock(addr, size uint64) decoder {
	if b, ok := c.arrayBlocks[addr]; ok && uint64(len(b.Data))+4 == size {
		return b
	}
	d := c.r.block(c.path, addr, size)
	d.checksum()
	if d.err == nil && len(c.arrayBlocks) < 64 && size <= min(c.r.Limit, 1<<20)-c.retained {
		if c.arrayBlocks == nil {
			c.arrayBlocks = make(map[uint64]decoder)
		}
		c.arrayBlocks[addr] = d
		c.retained += size
	}
	return d
}

func (c *chunkReader) loadPage(addr, page, size, first, count uint64) error {
	stride := size*c.width + 4
	if page > (Undefined-addr)/stride {
		return &Error{c.path, c.r.Base + c.ds.Address, "array page address", ErrLimit}
	}
	d := c.arrayBlock(addr+page*stride, count*c.width+4)
	if d.err != nil {
		return d.err
	}
	c.fixedEntries, c.firstEntry, c.count = &d, first, count
	return nil
}

// Each doubling-table row doubles capacity by alternating block growth
// and pointer count growth. Small rows have individual pointers in EAIB.
type eaGeometry struct{ minimum, directRows, directPointers, pointers, page uint64 }

func (g eaGeometry) row(row uint64) (first, blocks, size uint64) {
	return 4 + g.minimum*((1<<row)-1), 1 << (row / 2), g.minimum << ((row + 1) / 2)
}

var standardEA = eaGeometry{16, 4, 6, 31, 1024}

func (c *chunkReader) extensible(i uint64) (chunkRef, error) {
	if c.fixedEntries != nil && i >= c.firstEntry && i-c.firstEntry < c.count {
		d := *c.fixedEntries
		d.take((i - c.firstEntry) * c.width)
		return c.entry(&d, c.kind, c.width)
	}
	h := c.arrayBlock(c.ds.Address, 72)
	h.expect("EAHD\x00")
	kind, width := h.uint(1), h.uint(1)
	params := h.take(5)
	g := standardEA
	if slices.Equal(params, []byte{32, 4, 64, 32, 11}) {
		g = eaGeometry{64, 10, 62, 79, 2048}
	} else if !slices.Equal(params, []byte{32, 4, 16, 4, 10}) {
		h.fail("extensible array parameters", ErrUnsupported)
	}
	h.take(32)
	total := h.uint(8)
	if total > 1<<32 || width < 8 || width > 20 {
		h.fail("extensible array geometry", ErrInvalid)
	}
	h.take(8)
	addr := h.uint(8)
	if h.err != nil {
		return chunkRef{}, h.err
	}
	if i >= total {
		return chunkRef{addr: Undefined}, nil
	}
	d := c.arrayBlock(addr, 18+4*width+g.pointers*8)
	d.expect("EAIB\x00")
	if d.uint(1) != kind || d.uint(8) != c.ds.Address {
		d.fail("extensible array owner", ErrInvalid)
	}
	if d.err != nil {
		return chunkRef{}, d.err
	}
	c.kind, c.width = kind, width
	if i < 4 {
		c.fixedEntries, c.firstEntry, c.count = &d, 0, min(total, 4)
		return c.extensible(i)
	}
	d.take(4 * width)
	row := uint64(bits.Len64((i-4)/g.minimum+1) - 1)
	first, blocks, n := g.row(row)
	block := (i - first) / n
	slot := g.directPointers + row - g.directRows
	if row < g.directRows {
		slot = block
		for j := uint64(0); j < row; j++ {
			slot += 1 << (j / 2)
		}
	}
	d.take(slot * 8)
	next := d.uint(8)
	if d.err != nil {
		return chunkRef{}, d.err
	}
	missing := chunkRef{addr: Undefined}
	if next == Undefined {
		return missing, nil
	}
	pages := n / g.page
	page := (i - first) % n / g.page
	if row >= g.directRows {
		bitmapBytes := uint64(0)
		if pages > 1 {
			bitmapBytes = blocks * ((pages + 7) / 8)
		}
		s := c.arrayBlock(next, 22+bitmapBytes+8*blocks)
		s.expect("EASB\x00")
		if s.uint(1) != kind || s.uint(8) != c.ds.Address || s.uint(4) != first-4 {
			s.fail("extensible superblock", ErrInvalid)
		}
		bitmap := s.take(bitmapBytes)
		s.take(block * 8)
		next = s.uint(8)
		if s.err != nil {
			return chunkRef{}, s.err
		}
		if next == Undefined || pages > 1 && !bitSet(bitmap, block*pages+page) {
			return missing, nil
		}
	}
	offset := first - 4 + block*n
	if row < g.directRows {
		offset = first - 4 + slot*n
	}
	first += block * n
	length := uint64(22)
	if pages <= 1 {
		length += n * width
	}
	b := c.arrayBlock(next, length)
	b.expect("EADB\x00")
	if b.uint(1) != kind || b.uint(8) != c.ds.Address {
		b.fail("extensible data block owner", ErrInvalid)
	}
	if b.uint(4) != offset {
		b.fail("extensible data block offset", ErrInvalid)
	}
	if b.err != nil {
		return chunkRef{}, b.err
	}
	if pages > 1 {
		if err := c.loadPage(next+length, page, g.page, first+page*g.page, g.page); err != nil {
			return chunkRef{}, err
		}
		c.count = min(c.count, total-c.firstEntry)
	} else {
		c.fixedEntries, c.firstEntry, c.count = &b, first, min(n, total-first)
	}
	return c.extensible(i)
}
