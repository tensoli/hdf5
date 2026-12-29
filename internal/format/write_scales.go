package format

import (
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// AddDimensionScales materializes ordinary attributes in the concrete plan.
// All objects and hard aliases must already exist; Write resolves addresses.
func (root *Node) AddDimensionScales(prefix string) error {
	ref := Datatype{Class: "reference", Size: 8}
	reverse := Datatype{Class: "compound", Size: 16, Fields: []Field{
		{Name: "dataset", Type: ref},
		{Name: "dimension", Offset: 8, Type: Datatype{Class: "uint", Size: 4}},
	}}
	back := make(map[*Node]*Values)
	text := func(s string) *Values {
		return &Values{Type: Datatype{Class: "string", Size: uint64(len(s) + 1)}, Raw: append([]byte(s), 0)}
	}
	var visit func(string, *Node) error
	visit = func(p string, n *Node) error {
		if len(prefix)+len(p) > 65536 || strings.Count(prefix, "/")+strings.Count(p, "/") > 128 {
			return fmt.Errorf("%s: %w", p, ErrLimit)
		}
		for _, key := range slices.Sorted(maps.Keys(n.Children)) {
			if err := visit(strings.TrimSuffix(p, "/")+"/"+key, n.Children[key]); err != nil {
				return err
			}
		}
		d := n.Scales
		if d == nil {
			return nil
		}
		if n.Data == nil || n.Null || d.Axes != nil && len(d.Axes) != len(n.Data.Shape) {
			return fmt.Errorf("%s: invalid dimension scale shape: %w", p, ErrInvalid)
		}
		if n.Attrs == nil {
			n.Attrs = make(map[string]*Values)
		}
		for name := range n.Attrs {
			if n.ScaleAttribute(name) {
				return fmt.Errorf("%s/@%s: conflicts with dimension scale metadata: %w", p, name, ErrInvalid)
			}
		}
		if d.IsScale {
			n.Attrs["CLASS"] = text(scaleClass)
			n.Attrs["NAME"] = text(d.Name)
		}
		shape := []uint64{uint64(len(d.Axes))}
		labels := &Values{Type: Datatype{Class: "string", Size: 16, Variable: true}, Shape: shape, Variable: make([][]byte, len(d.Axes))}
		forward := &Values{Type: Datatype{Class: "vlen", Size: 16, Base: &ref}, Shape: shape, Sequences: make([]Values, len(d.Axes))}
		for i, axis := range d.Axes {
			if axis.Label != "" {
				labels.Variable[i] = []byte(axis.Label)
				n.Attrs["DIMENSION_LABELS"] = labels
			}
			forward.Sequences[i] = Values{Type: ref, Shape: []uint64{uint64(len(axis.Scales))}, References: axis.Scales}
			seen := make(map[*Node]bool)
			for j, target := range axis.Scales {
				scale := root.referenceTarget(target)
				if d.IsScale || scale == nil || scale.Scales == nil || !scale.Scales.IsScale || seen[scale] {
					return fmt.Errorf("%s: axis %d invalid or duplicate scale %q: %w", p, i, target, ErrInvalid)
				}
				seen[scale] = true
				axis.Scales[j] = prefix + target
				n.Attrs["DIMENSION_LIST"] = forward
				v := back[scale]
				if v == nil {
					v = &Values{Type: reverse, Shape: []uint64{0}}
					back[scale] = v
				}
				v.Shape[0]++
				v.References = append(v.References, prefix+p)
				v.Raw = append(v.Raw, make([]byte, 16)...)
				binary.LittleEndian.PutUint32(v.Raw[len(v.Raw)-8:], uint32(i))
			}
		}
		return nil
	}
	if err := visit("/", root); err != nil {
		return err
	}
	for n, refs := range back {
		n.Attrs["REFERENCE_LIST"] = refs
	}
	return nil
}

func (n *Node) ScaleAttribute(name string) bool {
	switch name {
	case "CLASS", "NAME", "DIMENSION_LIST", "REFERENCE_LIST", "DIMENSION_LABELS":
		return n.Scales != nil
	}
	return false
}
