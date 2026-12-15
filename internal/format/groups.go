package format

import (
	"encoding/binary"
	"strings"
)

func (o *Object) group() {
	if o.Links == nil {
		o.Links = make(map[string]Link)
	}
}

func (o *Object) add(d *decoder, name string, l Link) {
	o.group()
	if _, dup := o.Links[name]; dup || name == "" || strings.ContainsAny(name, "/\x00") {
		d.fail("link name", ErrInvalid)
	}
	if l.Address == Undefined && l.Soft == "" && l.External == "" {
		d.fail("link target", ErrInvalid)
	}
	if d.err == nil {
		o.Links[name] = l
	}
}

func (o *Object) link(d *decoder) {
	if d.uint(1) != 1 {
		d.fail("link version", ErrUnsupported)
	}
	flags := d.uint(1)
	if flags&^31 != 0 {
		d.fail("link flags", ErrUnsupported)
	}
	var kind uint64
	if flags&8 != 0 {
		kind = d.uint(1)
	}
	if flags&4 != 0 {
		d.take(8)
	}
	if flags&16 != 0 {
		d.take(1)
	}
	name := string(d.take(d.uint(1 << (flags & 3))))
	l := Link{Address: Undefined}
	switch kind {
	case 0:
		l.Address = d.uint(8)
	case 1:
		l.Soft = string(d.take(d.uint(2)))
	case 64:
		target := d.sub(d.uint(2))
		if target.uint(1) != 0 {
			target.fail("external link version", ErrUnsupported)
		}
		l.External = target.cstring()
		l.Soft = target.cstring()
		d.absorb(target.err)
	default:
		d.fail("user-defined link", ErrUnsupported)
	}
	o.add(d, name, l)
}

// Legacy symbol tables store names and soft-link targets in a local heap.
func (r *reader) symbolTable(d *decoder, o *Object) {
	o.group()
	tree, heap := d.uint(8), d.uint(8)
	if d.err != nil {
		return
	}
	h := r.block(d.Path, heap, 32)
	h.expect("HEAP\x00")
	h.take(3)
	size := h.uint(8)
	h.take(8)
	addr := h.uint(8)
	if h.err != nil {
		d.absorb(h.err)
		return
	}
	names := r.block(d.Path, addr, size)
	if names.err != nil {
		d.absorb(names.err)
		return
	}
	get := func(offset uint64) string {
		n := names
		n.take(offset)
		name := n.cstring()
		d.absorb(n.err)
		return name
	}
	seen := make(map[uint64]bool)
	var walk func(uint64, int)
	walk = func(a uint64, parent int) {
		if seen[a] {
			d.fail("cyclic symbol tree", ErrInvalid)
			return
		}
		seen[a] = true
		b := r.block(d.Path, a, 24)
		b.expect("TREE\x00")
		level, count := int(b.uint(1)), b.uint(2)
		if level >= parent {
			b.fail("symbol tree level", ErrInvalid)
		}
		if b.err != nil {
			d.absorb(b.err)
			return
		}
		b = r.block(d.Path, a+24, count*16+8)
		for range count {
			b.take(8)
			child := b.uint(8)
			if b.err != nil {
				d.absorb(b.err)
				return
			}
			if level > 0 {
				walk(child, level)
			} else {
				node := r.block(d.Path, child, 8)
				node.expect("SNOD\x01")
				node.take(1)
				n := node.uint(2)
				if node.err != nil {
					d.absorb(node.err)
					return
				}
				node = r.block(d.Path, child+8, n*40)
				for range n {
					if node.err != nil {
						break
					}
					name := get(node.uint(8))
					l := Link{Address: node.uint(8)}
					cache := node.uint(4)
					node.take(4)
					if cache == 2 {
						l.Address = Undefined
						l.Soft = get(node.uint(4))
						node.take(12)
					} else if cache <= 1 {
						node.take(16)
					} else {
						node.fail("symbol cache", ErrUnsupported)
					}
					o.add(&node, name, l)
					if d.err != nil {
						return
					}
				}
				d.absorb(node.err)
			}
			if d.err != nil {
				return
			}
		}
		d.absorb(b.err)
	}
	walk(tree, 32)
}

// Dense groups in the producer corpus use a depth-zero name index and
// a single direct fractal heap block. Do not treat larger indexes as empty.
func (r *reader) linkInfo(d *decoder, o *Object, attrs bool) {
	if d.uint(1) != 0 {
		d.fail("index info version", ErrUnsupported)
	}
	flags := d.uint(1)
	if flags&1 != 0 {
		if attrs {
			d.take(2)
		} else {
			d.take(8)
		}
	}
	heap, index := d.uint(8), d.uint(8)
	if flags&2 != 0 {
		d.take(8)
	}
	if d.err != nil || heap == Undefined && index == Undefined {
		return
	}
	if attrs {
		d.fail("dense attributes", ErrUnsupported)
		return
	}
	h := r.block(d.Path, heap, 146)
	h.checksum()
	h.expect("FRHP\x00")
	if h.uint(2) != 7 || h.uint(2) != 0 {
		h.fail("heap ID or filters", ErrUnsupported)
	}
	flags = h.uint(1)
	// Heap statistics and doubling table width precede the initial block size.
	h.take(102)
	size := h.uint(8)
	h.take(8)
	if h.uint(2) != 32 {
		h.fail("heap offset width", ErrUnsupported)
	}
	h.take(2)
	root := h.uint(8)
	if h.uint(2) != 0 {
		h.fail("indirect fractal heap", ErrUnsupported)
	}
	if h.err != nil {
		d.absorb(h.err)
		return
	}
	block := r.block(d.Path, root, size)
	payload := block.Data
	block.expect("FHDB\x00")
	if block.uint(8) != heap || block.uint(4) != 0 {
		block.fail("direct heap owner or offset", ErrInvalid)
	}
	if flags&2 != 0 {
		sum := block.uint(4)
		if block.err == nil {
			binary.LittleEndian.PutUint32(payload[17:21], 0)
			if uint64(Checksum(payload)) != sum {
				block.fail("direct heap", ErrChecksum)
			}
		}
	}
	if block.err != nil {
		d.absorb(block.err)
		return
	}
	t := r.block(d.Path, index, 38)
	t.checksum()
	t.expect("BTHD\x00\x05")
	nodeSize := t.uint(4)
	if t.uint(2) != 11 || t.uint(2) != 0 {
		t.fail("dense link index depth or record width", ErrUnsupported)
	}
	t.take(2)
	leaf, count := t.uint(8), t.uint(2)
	if t.uint(8) != count || count*11+10 > nodeSize {
		t.fail("link record count", ErrInvalid)
	}
	if t.err != nil {
		d.absorb(t.err)
		return
	}
	b := r.block(d.Path, leaf, count*11+10)
	b.checksum()
	b.expect("BTLF\x00\x05")
	for range count {
		b.take(4) // name hash
		if b.uint(1) != 0 {
			b.fail("unmanaged heap ID", ErrUnsupported)
		}
		off, n := b.uint(4), b.uint(2)
		if off < size-uint64(len(block.Data)) || off > size || n > size-off {
			b.fail("heap link extent", ErrInvalid)
		}
		if b.err != nil {
			break
		}
		m := decoder{Cursor: Cursor{d.Path, r.Base + root + off, payload[off : off+n]}}
		o.link(&m)
		b.absorb(m.err)
	}
	d.absorb(b.err)
}
