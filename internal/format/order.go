package format

import (
	"fmt"
	"maps"
	"math"
	"slices"
)

// Positions can have gaps after deletion. Never allocate by the largest
// position, or assume that header or name-index order is creation order.
type creationOrder struct {
	tracked bool
	entries map[uint64]orderEntry
}
type orderEntry struct{ name, id string }

func (c *creationOrder) add(d *decoder, name string, pos uint64, id string) {
	if d.err != nil {
		return
	}
	if c.entries == nil {
		c.entries = make(map[uint64]orderEntry)
	}
	if _, ok := c.entries[pos]; ok {
		d.fail("duplicate creation order", ErrInvalid)
		return
	}
	c.entries[pos] = orderEntry{name, id}
}

func (c *creationOrder) names(path string, offset uint64, count int) ([]string, error) {
	if !c.tracked && len(c.entries) == 0 {
		return nil, nil
	}
	if !c.tracked || len(c.entries) != count {
		return nil, &Error{path, offset, "incomplete creation order", ErrInvalid}
	}
	names := make([]string, 0, count)
	for _, pos := range slices.Sorted(maps.Keys(c.entries)) {
		names = append(names, c.entries[pos].name)
	}
	return names, nil
}

func (c *creationOrder) checkIndex(r *reader, path string, addr uint64, attrs bool) error {
	kind, width := byte(6), uint64(15)
	if attrs {
		kind, width = 9, 13
	}
	var prev uint64
	count := 0
	err := r.treeRecords(path, addr, kind, width, func(rec *decoder) {
		var pos uint64
		var id []byte
		if attrs {
			id = rec.take(8)
			if rec.uint(1) != 0 {
				rec.fail("shared attribute index", ErrUnsupported)
				return
			}
			pos = rec.uint(4)
		} else {
			pos = rec.uint(8)
			id = rec.take(7)
		}
		if count > 0 && pos <= prev || c.entries[pos].id != string(id) {
			rec.fail("creation order index", ErrInvalid)
			return
		}
		prev = pos
		count++
	})
	if err != nil {
		return err
	}
	if count != len(c.entries) {
		return &Error{path, r.Base + addr, "creation order index count", ErrInvalid}
	}
	return nil
}

// SetOrder runs after links and generated attributes are known. Own the
// slices because recording can extend them after the caller returns.
func (root *Node) SetOrder(orders map[string][]string, attrs bool) error {
	for path, names := range orders {
		n := root.concreteNode(path)
		if n == nil || !attrs && (n.Data != nil || n.Datatype != nil) {
			return fmt.Errorf("%s: invalid creation order target: %w", path, ErrInvalid)
		}
		if names == nil {
			continue
		}
		count := len(n.Children) + len(n.links)
		if attrs {
			count = len(n.Attrs)
			if count > math.MaxUint16 {
				return fmt.Errorf("%s: tracked attribute count: %w", path, ErrLimit)
			}
		}
		if len(names) != count {
			return fmt.Errorf("%s: creation order requires %d names: %w", path, count, ErrInvalid)
		}
		seen := make(map[string]bool, count)
		for _, name := range names {
			_, exists := n.links[name]
			exists = exists || n.Children[name] != nil
			if attrs {
				exists = n.Attrs[name] != nil
			}
			if !exists || seen[name] {
				return fmt.Errorf("%s: unknown or repeated creation order name %q: %w", path, name, ErrInvalid)
			}
			seen[name] = true
		}
		if attrs {
			n.attrOrder = slices.Clone(names)
		} else {
			n.linkOrder = slices.Clone(names)
		}
	}
	return nil
}
