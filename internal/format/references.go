package format

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"strings"
)

// VLEN children have their own Values and reference lists. Only fixed
// slots within one element contribute to its inline reference count.
func referenceCount(t Datatype) int {
	switch t.Class {
	case "reference":
		return 1
	case "compound":
		n := 0
		for _, f := range t.Fields {
			n += referenceCount(f.Type)
		}
		return n
	case "array":
		return int(t.Size/t.Base.Size) * referenceCount(*t.Base)
	}
	return 0
}

func HasReferences(t Datatype) bool {
	switch t.Class {
	case "reference":
		return true
	case "compound":
		for _, f := range t.Fields {
			if HasReferences(f.Type) {
				return true
			}
		}
	case "array", "vlen":
		return t.Base != nil && HasReferences(*t.Base)
	}
	return false
}

// Visit reference slots in packed file order without touching other bytes.
func referenceSlots(t Datatype, data []byte, visit func([]byte) error) error {
	for len(data) > 0 {
		p := data[:t.Size]
		data = data[t.Size:]
		switch t.Class {
		case "reference":
			if err := visit(p); err != nil {
				return err
			}
		case "array":
			if err := referenceSlots(*t.Base, p, visit); err != nil {
				return err
			}
		case "compound":
			for _, f := range t.Fields {
				if referenceCount(f.Type) == 0 {
					continue
				}
				if err := referenceSlots(f.Type, p[f.Offset:f.Offset+f.Type.Size], visit); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *reader) readReferences(p string, v *Values, limit *uint64, offset uint64) error {
	n := referenceCount(v.Type)
	if n == 0 || len(v.Raw) == 0 {
		return nil
	}
	if uint64(n) > v.Type.Size/8 {
		return &Error{p, offset, "overlapping object references", ErrInvalid}
	}
	count := n * (len(v.Raw) / int(v.Type.Size))
	size, err := ByteSize(16, []uint64{uint64(count)}, *limit)
	if err != nil {
		return &Error{p, offset, "reference paths", err}
	}
	*limit -= uint64(size)
	v.References = make([]string, 0, count)
	return referenceSlots(v.Type, v.Raw, func(slot []byte) error {
		addr := binary.LittleEndian.Uint64(slot)
		target := r.paths[addr]
		if addr != 0 && target == "" {
			return &Error{p, offset, fmt.Sprintf("dangling object reference %#x", addr), ErrInvalid}
		}
		v.References = append(v.References, target)
		return nil
	})
}

func (m *Metadata) ResolveReference(v *Values, index int) (*Object, error) {
	if v == nil || index < 0 || index >= len(v.References) || !HasReferences(v.Type) {
		return nil, ErrInvalid
	}
	p := v.References[index]
	if p == "" {
		return nil, nil
	}
	if !path.IsAbs(p) || path.Clean(p) != p {
		return nil, ErrInvalid
	}
	return m.Lookup(p)
}

// A reference names an existing object, including through hard aliases.
// Never traverse external or symbolic links during file creation.
func (root *Node) referenceTarget(p string) *Node {
	if p == "/" {
		return root
	}
	if len(p) > 65536 || !path.IsAbs(p) || path.Clean(p) != p {
		return nil
	}
	n := root
	for part := range strings.SplitSeq(p[1:], "/") {
		next := n.Children[part]
		if next == nil {
			next = n.links[part].target
		}
		if next == nil {
			return nil
		}
		n = next
	}
	return n
}

// Reserve a short object header before data emission. This makes forward,
// cyclic and self references usable even inside compressed chunks. The real
// messages follow in one checksummed continuation at their usual location.
func (n *Node) continuationSize() uint64 {
	if n.attrOrder != nil {
		return 6 + 16
	}
	return 4 + 16
}

func (w *writer) reserveTarget(target *Node) error {
	if _, ok := w.addresses[target]; ok {
		return nil
	}
	referenceHeaderSize := 10 + target.continuationSize() + 4
	if w.end > math.MaxInt64-referenceHeaderSize {
		return ErrLimit
	}
	w.addresses[target] = w.end
	w.end += referenceHeaderSize
	return nil
}

func (w *writer) reserveValues(v *Values, depth int) error {
	if p := v.Type.Committed; p != "" {
		target := w.root.referenceTarget(p)
		if depth != 0 || target == nil || target.Datatype == nil {
			return fmt.Errorf("committed type %q: %w", p, ErrInvalid)
		}
		got, err := encodeType(v.Type, 0)
		if err != nil {
			return err
		}
		want, err := encodeType(*target.Datatype, 0)
		if err != nil || !bytes.Equal(got, want) {
			return fmt.Errorf("type differs from %q: %w", p, ErrInvalid)
		}
		if err = w.reserveTarget(target); err != nil {
			return err
		}
		w.typeUses[target]++
	}
	if depth > 32 {
		return ErrLimit
	}
	for _, p := range v.References {
		if p == "" {
			continue
		}
		target := w.root.referenceTarget(p)
		if target == nil {
			return fmt.Errorf("object reference %q: %w", p, ErrInvalid)
		}
		if err := w.reserveTarget(target); err != nil {
			return err
		}
	}
	for i := range v.Sequences {
		if err := w.reserveValues(&v.Sequences[i], depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (w *writer) reserveReferences(n *Node, p string, depth int) error {
	if n == nil || depth > 128 || len(p) > 65536 {
		return ErrInvalid
	}
	if n.aliases != 0 {
		if err := w.reserveTarget(n); err != nil {
			return err
		}
	}
	if n.Data != nil {
		if err := w.reserveValues(n.Data, 0); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if n.archive != nil && HasReferences(n.Data.Type) && !n.FillOnly {
			if err := n.archive.each(func(_ Selection, v *Values) error {
				v.Type.Committed = ""
				return w.reserveValues(v, 0)
			}); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
	}
	p = strings.TrimSuffix(p, "/") + "/"
	for _, name := range slices.Sorted(maps.Keys(n.Attrs)) {
		if n.Attrs[name] == nil {
			return ErrInvalid
		}
		if err := w.reserveValues(n.Attrs[name], 0); err != nil {
			return fmt.Errorf("%s@%s: %w", p, name, err)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(n.Children)) {
		if err := w.reserveReferences(n.Children[name], p+name, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func checkReferences(v *Values, size int) error {
	n := referenceCount(v.Type)
	if n == 0 || size == 0 {
		if len(v.References) != 0 || len(v.Raw) != size {
			return ErrInvalid
		}
		return nil
	}
	if len(v.References) == 0 {
		// Zero-initialized storage contains only null references. Never
		// copy physical addresses from another file without logical targets.
		if len(v.Raw) != size {
			return ErrInvalid
		}
		return referenceSlots(v.Type, v.Raw, func(slot []byte) error {
			if binary.LittleEndian.Uint64(slot) != 0 {
				return ErrInvalid
			}
			return nil
		})
	}
	if len(v.References) != n*(size/int(v.Type.Size)) {
		return ErrInvalid
	}
	if len(v.Raw) != size && !(len(v.Raw) == 0 && v.Type.Class == "reference") {
		return ErrInvalid
	}
	return nil
}

func (w *writer) packReferences(v *Values) ([]byte, error) {
	if len(v.References) == 0 {
		return v.Raw, nil
	}
	if w.root == nil {
		return nil, ErrUnsupported
	}
	data := slices.Clone(v.Raw)
	if len(data) == 0 {
		data = make([]byte, 8*len(v.References))
	}
	i := 0
	err := referenceSlots(v.Type, data, func(slot []byte) error {
		p := v.References[i]
		i++
		var addr uint64
		if p != "" {
			var ok bool
			addr, ok = w.addresses[w.root.referenceTarget(p)]
			if !ok {
				return ErrInvalid
			}
		}
		binary.LittleEndian.PutUint64(slot, addr)
		return nil
	})
	return data, err
}
