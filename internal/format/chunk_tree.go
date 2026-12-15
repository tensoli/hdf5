package format

const maxChunkRecordsBytes = 64 << 20

func (idx chunkIndex) treeRecordWidth(rank int) int {
	_, entry := idx.encoding()
	return int(entry) + 8*rank
}

// The last coordinate varies fastest in both the input grid and the
// lexicographically sorted V2 keys. Absent chunks have no record.
func (w *writer) chunkTree(node *Node, idx chunkIndex) (uint64, error) {
	filtered, _ := idx.encoding()
	width := idx.treeRecordWidth(len(node.Chunks))
	var records encoder
	coords := make([]uint64, len(node.Chunks))
	for i, ref := range idx.entries {
		if ref.addr == Undefined {
			continue
		}
		if len(records) > maxChunkRecordsBytes-width {
			return 0, ErrLimit
		}
		var err error
		records, err = idx.records(records, i, 1)
		if err != nil {
			return 0, err
		}
		slot := uint64(i)
		for axis := len(coords) - 1; axis >= 0; axis-- {
			span := (node.Data.Shape[axis]-1)/node.Chunks[axis] + 1
			coords[axis] = slot % span
			slot /= span
		}
		for _, coord := range coords {
			records.u64(coord)
		}
	}
	return w.writeTree(10+filtered, width, records)
}

// Hold only the last search path. A selection must not read or verify
// unrelated leaves, and internal separators are themselves data records.
type chunkTree struct {
	*treeHeader
	path  []treePointer
	nodes []treeNode
}

func (c *chunkReader) treeV2(start []uint64) (chunkRef, error) {
	t := c.treeIndex
	if t == nil {
		kind, width := byte(10), uint64(8+8*len(start))
		if len(c.ds.Filters) > 0 {
			kind = 11
			_, entry := (chunkIndex{size: c.size, filtered: true}).encoding()
			if c.ds.LayoutVersion == 5 {
				entry = 20
			}
			width += uint64(entry) - 8
		}
		h, err := c.r.openTree(c.path, c.ds.Address, kind, width)
		if err != nil {
			return chunkRef{}, err
		}
		t = &chunkTree{h, make([]treePointer, len(h.levels)), make([]treeNode, len(h.levels))}
		c.treeIndex = t
	}
	missing := chunkRef{addr: Undefined}
	if t.empty() {
		return missing, nil
	}
	p := t.root
	for d := len(t.levels) - 1; d >= 0; d-- {
		if t.path[d] != p || p.count == 0 {
			node, err := t.node(c.r, c.path, p, d)
			if err != nil {
				return chunkRef{}, err
			}
			t.path[d], t.nodes[d] = p, node
		}
		node := t.nodes[d]
		lo, hi := uint64(0), p.count
		for lo < hi {
			mid := (lo + hi) / 2
			b := node.records
			b.take(mid * t.width)
			rec := b.sub(t.width)
			ref, err := c.entry(&rec, uint64(t.kind-10), t.width-uint64(8*len(start)))
			if err != nil {
				return chunkRef{}, err
			}
			cmp := 0
			for i, x := range start {
				got, want := rec.uint(8), x/c.ds.Chunks[i]
				if got < want {
					cmp = -1
					break
				}
				if got > want {
					cmp = 1
					break
				}
			}
			if rec.err != nil {
				return chunkRef{}, rec.err
			}
			if cmp == 0 {
				if ref.addr == Undefined {
					return chunkRef{}, &Error{c.path, rec.Offset, "chunk tree address", ErrInvalid}
				}
				return ref, nil
			}
			if cmp < 0 {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		if d == 0 {
			break
		}
		l := t.levels[d]
		node.links.take(lo * l.pointerBytes())
		p = l.child(&node.links)
		if node.links.err != nil {
			return chunkRef{}, node.links.err
		}
	}
	return missing, nil
}
