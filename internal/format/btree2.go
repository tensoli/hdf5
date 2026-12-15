package format

import (
	"math"
	"math/bits"
)

// V2 B-trees store records in internal nodes as well as leaves. Child
// pointers encode counts using widths derived from the level's capacity,
// not the actual number of records.
type treeLevel struct {
	capacity, total        uint64
	countBytes, totalBytes int
}

func (l treeLevel) pointerBytes() uint64 { return 8 + uint64(l.countBytes+l.totalBytes) }

func treeLevels(nodeSize, width uint64, depth int) ([]treeLevel, error) {
	if width == 0 || nodeSize < 10+width || depth > 32 {
		return nil, ErrInvalid
	}
	leaf := (nodeSize - 10) / width
	if leaf > math.MaxUint16 {
		return nil, ErrUnsupported
	}
	levels := []treeLevel{{capacity: leaf, total: leaf}}
	for range depth {
		prev := levels[len(levels)-1]
		l := treeLevel{countBytes: (bits.Len64(leaf) + 7) / 8}
		if len(levels) > 1 {
			l.totalBytes = (bits.Len64(prev.total) + 7) / 8
		}
		ptr := l.pointerBytes()
		if nodeSize < 10+width+2*ptr {
			return nil, ErrInvalid
		}
		l.capacity = (nodeSize - 10 - ptr) / (width + ptr)
		if prev.total > (math.MaxUint64-l.capacity)/(l.capacity+1) {
			return nil, ErrLimit
		}
		l.total = l.capacity + (l.capacity+1)*prev.total
		levels = append(levels, l)
	}
	return levels, nil
}

type treePointer struct{ addr, count, total uint64 }

type treeHeader struct {
	root        treePointer
	levels      []treeLevel
	kind        byte
	width, addr uint64
}

func (r *reader) openTree(path string, addr uint64, kind byte, width uint64) (*treeHeader, error) {
	h := r.block(path, addr, 38)
	h.checksum()
	h.expect("BTHD\x00")
	if h.uint(1) != uint64(kind) {
		h.fail("B-tree type", ErrInvalid)
	}
	size := h.uint(4)
	if h.uint(2) != width {
		h.fail("B-tree record width", ErrUnsupported)
	}
	depth := int(h.uint(2))
	h.take(2)
	root := treePointer{h.uint(8), h.uint(2), h.uint(8)}
	if h.err != nil {
		return nil, h.err
	}
	levels, err := treeLevels(size, width, depth)
	if err != nil {
		return nil, &Error{path, r.Base + addr, "B-tree geometry", err}
	}
	return &treeHeader{root, levels, kind, width, addr}, nil
}

func (t *treeHeader) empty() bool {
	return t.root.total == 0 && t.root.count == 0 && t.root.addr == Undefined && len(t.levels) == 1
}

type treeNode struct {
	records, links decoder
}

func (t *treeHeader) node(r *reader, path string, p treePointer, d int) (treeNode, error) {
	l := t.levels[d]
	if p.addr >= r.End-r.Base || p.count == 0 || p.count > l.capacity || p.total > l.total || p.total < p.count || d == 0 && p.total != p.count {
		return treeNode{}, &Error{path, r.Base + t.addr, "B-tree child address or count", ErrInvalid}
	}
	n := 10 + p.count*t.width
	signature := "BTLF\x00"
	if d > 0 {
		n += (p.count + 1) * l.pointerBytes()
		signature = "BTIN\x00"
	}
	b := r.block(path, p.addr, n)
	b.checksum()
	b.expect(signature)
	if b.uint(1) != uint64(t.kind) {
		b.fail("B-tree node type", ErrInvalid)
	}
	records := b.sub(p.count * t.width)
	return treeNode{records, b}, b.err
}

func (l treeLevel) child(b *decoder) treePointer {
	child := treePointer{addr: b.uint(8), count: b.uint(l.countBytes)}
	child.total = child.count
	if l.totalBytes > 0 {
		child.total = b.uint(l.totalBytes)
	}
	return child
}

func (r *reader) treeRecords(path string, addr uint64, kind byte, width uint64, visit func(*decoder)) error {
	t, err := r.openTree(path, addr, kind, width)
	if err != nil || t.empty() {
		return err
	}
	seen := make(map[uint64]bool)
	var walk func(treePointer, int) error
	walk = func(p treePointer, d int) error {
		l := t.levels[d]
		if seen[p.addr] {
			return &Error{path, r.Base + addr, "B-tree child address or count", ErrInvalid}
		}
		seen[p.addr] = true
		node, err := t.node(r, path, p, d)
		if err != nil {
			return err
		}
		records, b := node.records, node.links
		left := p.total
		for i := uint64(0); i <= p.count; i++ {
			if d > 0 {
				child := l.child(&b)
				if b.err != nil {
					return b.err
				}
				if child.total > left {
					return &Error{path, b.Offset, "B-tree subtree count", ErrInvalid}
				}
				left -= child.total
				if err := walk(child, d-1); err != nil {
					return err
				}
			}
			if i < p.count {
				rec := records.sub(width)
				visit(&rec)
				if rec.err != nil {
					return rec.err
				}
			}
		}
		if left != p.count {
			return &Error{path, b.Offset, "B-tree record total", ErrInvalid}
		}
		return nil
	}
	return walk(t.root, len(t.levels)-1)
}

// writeTree bulk-loads sorted, fixed-width records. Split each level into
// equally populated subtrees, promoting the separators into the parent.
func (w *writer) writeTree(kind byte, width int, records []byte) (uint64, error) {
	size := 512
	if kind == 10 || kind == 11 {
		size = 2048
	}
	if width <= 0 || len(records) == 0 || len(records)%width != 0 {
		return 0, ErrInvalid
	}
	count := uint64(len(records) / width)
	depth := 0
	var levels []treeLevel
	for {
		var err error
		levels, err = treeLevels(uint64(size), uint64(width), depth)
		if err != nil {
			return 0, err
		}
		if levels[depth].total >= count {
			break
		}
		depth++
	}
	var write func([]byte, int) (treePointer, error)
	write = func(data []byte, d int) (treePointer, error) {
		l := levels[d]
		p := treePointer{total: uint64(len(data) / width)}
		b := encoder("BTLF\x00")
		if d > 0 {
			b = encoder("BTIN\x00")
		}
		b = append(b, kind)
		if d == 0 {
			p.count = p.total
			b = append(b, data...)
		} else {
			p.count = p.total / (levels[d-1].total + 1)
			if p.count == 0 {
				p.count = 1
			}
			var links encoder
			left := p.total - p.count
			for i := p.count + 1; i > 0; i-- {
				n := left / i
				left -= n
				k := int(n) * width
				child, err := write(data[:k], d-1)
				if err != nil {
					return p, err
				}
				links.u64(child.addr)
				links, err = AppendUint(links, l.countBytes, child.count)
				if err != nil {
					return p, err
				}
				if d > 1 {
					links, err = AppendUint(links, l.totalBytes, child.total)
					if err != nil {
						return p, err
					}
				}
				data = data[k:]
				if i > 1 {
					b = append(b, data[:width]...)
					data = data[width:]
				}
			}
			b = append(b, links...)
		}
		b = b.seal()
		if len(b) > size {
			return p, ErrLimit
		}
		var err error
		p.addr, err = w.emit(append(b, make([]byte, size-len(b))...))
		return p, err
	}
	root, err := write(records, depth)
	if err != nil {
		return 0, err
	}
	h := append(encoder("BTHD\x00"), kind)
	h.u32(uint64(size))
	h.u16(uint64(width))
	h.u16(uint64(depth))
	h = append(h, 100, 40)
	h.u64(root.addr)
	h.u16(root.count)
	h.u64(root.total)
	return w.emit(h.seal())
}
