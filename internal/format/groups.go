package format

import "strings"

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

func (o *Object) link(d *decoder) (string, uint64) {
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
	pos := uint64(Undefined)
	if flags&4 != 0 {
		pos = d.uint(8)
		if pos>>63 != 0 {
			d.fail("link creation order", ErrInvalid)
		}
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
	return name, pos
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

// The name index enumerates each link or attribute once, including the
// separators in internal B-tree nodes.
func (r *reader) linkInfo(d *decoder, o *Object, attrs bool, order *creationOrder) {
	if d.uint(1) != 0 {
		d.fail("index info version", ErrUnsupported)
	}
	flags := d.uint(1)
	if flags != 0 && flags != 1 && flags != 3 || attrs && order.tracked != (flags&1 != 0) {
		d.fail("creation order flags", ErrInvalid)
		return
	}
	order.tracked = flags&1 != 0
	if flags&1 != 0 {
		if attrs {
			d.take(2)
		} else {
			d.take(8)
		}
	}
	heap, index := d.uint(8), d.uint(8)
	orderIndex := uint64(Undefined)
	if flags&2 != 0 {
		orderIndex = d.uint(8)
	}
	if (heap == Undefined) != (index == Undefined) || flags&2 != 0 && (heap == Undefined) != (orderIndex == Undefined) {
		d.fail("dense index addresses", ErrInvalid)
	}
	if d.err != nil || heap == Undefined && index == Undefined {
		return
	}
	kind, width, idBytes := byte(5), uint64(11), 7
	if attrs {
		kind, width, idBytes = 8, 17, 8
	}
	h, err := r.openHeap(d.Path, heap, idBytes)
	if err != nil {
		d.absorb(err)
		return
	}
	err = r.treeRecords(d.Path, index, kind, width, func(rec *decoder) {
		if !attrs {
			rec.take(4) // link name hash
		}
		id := rec.sub(uint64(idBytes))
		var key string
		if orderIndex != Undefined {
			key = string(id.Data)
		}
		var pos uint64
		if attrs {
			if rec.uint(1) != 0 {
				rec.fail("shared dense attribute", ErrUnsupported)
				return
			}
			pos = rec.uint(4)
			rec.take(4) // name hash
		}
		m, err := h.object(r, &id)
		if err != nil {
			rec.absorb(err)
			return
		}
		var name string
		if attrs {
			name = r.attribute(&m, o)
		} else {
			name, pos = o.link(&m)
			if (pos != Undefined) != order.tracked {
				m.fail("link creation order", ErrInvalid)
			}
		}
		rec.absorb(m.err)
		if order.tracked {
			order.add(rec, name, pos, key)
		}
	})
	d.absorb(err)
	if d.err == nil && orderIndex != Undefined {
		d.absorb(order.checkIndex(r, d.Path, orderIndex, attrs))
	}
}
