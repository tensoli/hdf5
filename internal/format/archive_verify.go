package format

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
)

func (a *Archive) Verify(src Source) error {
	src.Limit = archiveLimit
	m, err := archiveMetadata(src)
	if err != nil {
		return err
	}
	if len(m.Objects) != len(a.meta.Objects) {
		return fmt.Errorf("archive object count: %w", ErrInvalid)
	}
	for addr, o := range m.Objects {
		path := m.paths[addr]
		n := a.nodes[path]
		if n == nil {
			return fmt.Errorf("%s: archive object identity: %w", path, ErrInvalid)
		}
		original, err := a.meta.Lookup(path)
		if err != nil {
			return err
		}
		if err = a.verifyObject(src, m, path, n, original, o); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

func (a *Archive) verifyObject(src Source, m *Metadata, path string, n *Node, old, o *Object) error {
	if !reflect.DeepEqual(old.Datatype, o.Datatype) || (old.Dataset == nil) != (o.Dataset == nil) ||
		(old.Links == nil) != (o.Links == nil) || len(old.Links) != len(o.Links) ||
		!reflect.DeepEqual(old.LinkOrder, o.LinkOrder) || !reflect.DeepEqual(old.AttributeOrder, o.AttributeOrder) ||
		len(old.Attributes) != len(o.Attributes) {
		return fmt.Errorf("archive metadata: %w", ErrInvalid)
	}
	for name, l := range old.Links {
		got, ok := o.Links[name]
		if !ok || got.External != l.External || got.Soft != l.Soft || m.paths[got.Address] != a.meta.paths[l.Address] {
			return fmt.Errorf("link %q: %w", name, ErrInvalid)
		}
	}
	for name, want := range n.Attrs {
		got, err := m.ReadAttribute(src, path, name, archiveLimit)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(old.Attributes[name].Space, o.Attributes[name].Space) || !sameArchiveValues(want, got) {
			return fmt.Errorf("attribute %q: %w", name, ErrInvalid)
		}
	}
	ds := o.Dataset
	if ds == nil {
		return nil
	}
	if !reflect.DeepEqual(ds.Type, old.Dataset.Type) || ds.Space.Null != n.Null || !slices.Equal(ds.Space.Shape, n.Data.Shape) {
		return fmt.Errorf("datatype or shape: %w", ErrInvalid)
	}
	for i, x := range ds.Space.Shape {
		if n.Unlimited&(1<<i) != 0 {
			x = Undefined
		}
		if ds.Space.Max[i] != x {
			return fmt.Errorf("maximum extent %d: %w", i, ErrInvalid)
		}
	}
	fill, err := archiveFill(m, ds)
	if err != nil {
		return err
	}
	if !bytes.Equal(fill, n.Fill) {
		return fmt.Errorf("fill: %w", ErrInvalid)
	}
	if n.Null {
		return nil
	}
	if n.FillOnly {
		if ds.Address != Undefined || ds.Layout == "compact" {
			return fmt.Errorf("sparse storage: %w", ErrInvalid)
		}
		return nil
	}
	return n.archive.each(func(s Selection, want *Values) error {
		got, err := m.Read(src, path, &s, 2*archiveLimit)
		if err != nil {
			return err
		}
		if !sameArchiveValues(want, got) {
			return fmt.Errorf("values at %v: %w", s.Start, ErrInvalid)
		}
		return nil
	})
}

func sameArchiveValues(a, b *Values) bool {
	if !reflect.DeepEqual(a.Type, b.Type) || !slices.Equal(a.Shape, b.Shape) ||
		!slices.Equal(a.References, b.References) || !slices.EqualFunc(a.Variable, b.Variable, bytes.Equal) ||
		len(a.Sequences) != len(b.Sequences) {
		return false
	}
	for i := range a.Sequences {
		if !sameArchiveValues(&a.Sequences[i], &b.Sequences[i]) {
			return false
		}
	}
	if a.Type.Variable {
		for i := range a.Variable {
			if allFill(a.Raw[i*16:(i+1)*16], nil) != allFill(b.Raw[i*16:(i+1)*16], nil) {
				return false
			}
		}
		return true
	}
	if a.Type.Class == "vlen" {
		return true
	}
	raw := func(v *Values) []byte {
		if len(v.References) == 0 {
			return v.Raw
		}
		p := slices.Clone(v.Raw)
		referenceSlots(v.Type, p, func(slot []byte) error { clear(slot); return nil })
		return p
	}
	return bytes.Equal(raw(a), raw(b))
}
