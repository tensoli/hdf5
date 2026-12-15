package format

import "math/bits"

// Unfiltered fractal heaps share the doubling table geometry for links and
// attributes. A managed ID uses a logical byte offset, not a file address.
type fractalHeap struct {
	addr, root, rows, width, start, maxDirect, maxManaged uint64
	idBytes, offBytes                                     int
	checksummed                                           bool
	blocks                                                map[uint64]heapBlock
	huge                                                  map[uint64]heapExtent
}

type heapExtent struct{ addr, size uint64 }
type heapBlock struct {
	offset, rows, size uint64
	data               Cursor
}

func (r *reader) openHeap(path string, addr uint64, idBytes int) (*fractalHeap, error) {
	d := r.block(path, addr, 146)
	header := d.Cursor
	d.expect("FRHP\x00")
	if d.uint(2) != uint64(idBytes) || d.uint(2) != 0 {
		d.fail("fractal heap ID or filters", ErrUnsupported)
	}
	if d.err != nil {
		return nil, d.err
	}
	if err := header.VerifyChecksum(); err != nil {
		return nil, err
	}
	h := &fractalHeap{addr: addr, idBytes: idBytes, blocks: make(map[uint64]heapBlock)}
	flags := d.uint(1)
	h.checksummed = flags&2 != 0
	h.maxManaged = d.uint(4)
	d.take(8)
	hugeIndex := d.uint(8)
	d.take(7 * 8)
	hugeCount := d.uint(8)
	d.take(2 * 8)
	h.width, h.start, h.maxDirect = d.uint(2), d.uint(8), d.uint(8)
	maxBits := d.uint(2)
	h.offBytes = int((maxBits + 7) / 8)
	d.take(2)
	h.root, h.rows = d.uint(8), d.uint(2)
	if d.err != nil {
		return nil, d.err
	}
	if maxBits == 0 || maxBits > 48 || h.offBytes+1 >= idBytes || bits.OnesCount64(h.width) != 1 ||
		bits.OnesCount64(h.start) != 1 || bits.OnesCount64(h.maxDirect) != 1 ||
		h.start < 32 || h.maxDirect < h.start || h.maxDirect > 1<<32 || h.rows > maxBits+1 {
		return nil, &Error{path, r.Base + addr, "fractal heap geometry", ErrInvalid}
	}
	if hugeCount != 0 {
		h.huge = make(map[uint64]heapExtent)
		err := r.treeRecords(path, hugeIndex, 1, 24, func(rec *decoder) {
			x := heapExtent{rec.uint(8), rec.uint(8)}
			id := rec.uint(8)
			if _, ok := h.huge[id]; ok || id == 0 {
				rec.fail("huge heap ID", ErrInvalid)
				return
			}
			h.huge[id] = x
		})
		if err != nil {
			return nil, err
		}
		if uint64(len(h.huge)) != hugeCount {
			return nil, &Error{path, r.Base + addr, "huge heap count", ErrInvalid}
		}
	}
	return h, nil
}

func (h *fractalHeap) block(r *reader, path string, addr, offset, rows, size uint64) (Cursor, error) {
	if old, ok := h.blocks[addr]; ok {
		if old.offset != offset || old.rows != rows || old.size != size {
			return Cursor{}, &Error{path, r.Base + h.addr, "aliased fractal heap block", ErrInvalid}
		}
		return old.data, nil
	}
	n := size
	sig := "FHDB\x00"
	if rows > 0 {
		n = 17 + uint64(h.offBytes) + 8*rows*h.width
		sig = "FHIB\x00"
	}
	b := r.block(path, addr, n)
	if rows > 0 {
		b.checksum()
	}
	data := b.Data
	b.expect(sig)
	if b.uint(8) != h.addr || b.uint(h.offBytes) != offset {
		b.fail("heap block owner or offset", ErrInvalid)
	}
	if rows == 0 && h.checksummed {
		sum := b.uint(4)
		if b.err == nil {
			clear(data[13+h.offBytes : 17+h.offBytes])
			if uint64(Checksum(data)) != sum {
				b.fail("direct heap", ErrChecksum)
			}
		}
	}
	if b.err != nil {
		return Cursor{}, b.err
	}
	h.blocks[addr] = heapBlock{offset, rows, size, b.Cursor}
	return b.Cursor, nil
}

func (h *fractalHeap) managed(r *reader, path string, off, n uint64) (decoder, error) {
	invalid := &Error{path, r.Base + h.addr, "managed heap extent", ErrInvalid}
	if n == 0 || n > h.maxManaged {
		return decoder{}, invalid
	}
	addr, base, rows, size := h.root, uint64(0), h.rows, h.start
	for rows > 0 {
		table, err := h.block(r, path, addr, base, rows, size)
		if err != nil {
			return decoder{}, err
		}
		// The first two rows have the same block size. Each subsequent
		// row doubles it, and spans as many bytes as all preceding rows.
		relative := off - base
		row := uint64(bits.Len64(relative / (h.width * h.start)))
		if row >= rows {
			return decoder{}, invalid
		}
		size = h.start
		if row > 0 {
			size <<= row - 1
			base += h.width * size
		}
		col := (off - base) / size
		if col >= h.width {
			return decoder{}, invalid
		}
		base += col * size
		if _, err = table.Take((row*h.width + col) * 8); err != nil {
			return decoder{}, err
		}
		addr, err = table.Uint(8)
		if err != nil {
			return decoder{}, err
		}
		if addr == Undefined {
			return decoder{}, invalid
		}
		if size <= h.maxDirect {
			break
		}
		next := uint64(bits.Len64(size / (h.width * h.start)))
		if next == 0 || next >= rows {
			return decoder{}, invalid
		}
		rows = next
	}
	block, err := h.block(r, path, addr, base, 0, size)
	if err != nil {
		return decoder{}, err
	}
	header := size - uint64(len(block.Data))
	if off-base < header {
		return decoder{}, invalid
	}
	if _, err = block.Take(off - base - header); err != nil {
		return decoder{}, err
	}
	d := decoder{Cursor: block}
	obj := d.sub(n)
	return obj, obj.err
}

func (h *fractalHeap) object(r *reader, id *decoder) (decoder, error) {
	flag := id.uint(1)
	switch flag {
	case 0:
		off, n := id.uint(h.offBytes), id.uint(h.idBytes-1-h.offBytes)
		if id.err != nil {
			return decoder{}, id.err
		}
		return h.managed(r, id.Path, off, n)
	case 0x10:
		x, ok := h.huge[id.uint(h.idBytes-1)]
		if !ok {
			id.fail("unknown huge heap ID", ErrInvalid)
			break
		}
		b := r.block(id.Path, x.addr, x.size)
		return b, b.err
	default:
		if flag&0xf0 == 0x20 {
			b := id.sub((flag & 15) + 1)
			return b, b.err
		}
		id.fail("fractal heap ID class", ErrUnsupported)
	}
	return decoder{}, id.err
}
