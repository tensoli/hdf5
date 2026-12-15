package format

import "fmt"

// Axis describes one dataset dimension. Scales are absolute hard-link paths
// in attachment order, not names from the scale datasets' NAME attributes.
type Axis struct {
	Label  string
	Scales []string
}

// DimensionScales describes HDF5 dimension scale metadata on one dataset.
type DimensionScales struct {
	IsScale bool
	Name    string
	Axes    []Axis
}

const scaleClass = "DIMENSION_SCALE"

func isScale(o *Object) bool {
	a := o.Attributes["CLASS"]
	return len(a.Space.Shape) == 0 && len(a.Strings) == 1 && a.Strings[0] == scaleClass
}

type scaleEdge struct {
	data, scale *Object
	axis        int
}

// DimensionScales shares a read budget across both sides of the association.
// The schema validator can also share it across consecutive dataset checks.
func (m *Metadata) DimensionScales(src Source, path string, budget *uint64) (*DimensionScales, error) {
	o, err := m.Lookup(path)
	if err != nil {
		return nil, &Error{path, m.Base, "lookup", err}
	}
	if src.Size < m.End || o.Dataset == nil || o.Dataset.Space.Null {
		return nil, &Error{path, m.Base, "dimension scales require a dataset dataspace", ErrInvalid}
	}
	src.Size = m.End
	r := reader{Source: src, Metadata: *m, remaining: *budget, heaps: make(map[uint64]map[uint64][]byte)}
	defer func() { *budget = r.remaining }()
	rank := len(o.Dataset.Space.Shape)
	info := &DimensionScales{IsScale: isScale(o), Axes: make([]Axis, rank)}
	if name, ok := o.Attributes["NAME"]; ok && info.IsScale {
		if len(name.Space.Shape) != 0 || len(name.Strings) != 1 {
			return nil, &Error{path, m.Base, "scale NAME", ErrInvalid}
		}
		info.Name = name.Strings[0]
	}
	if labels, ok := o.Attributes["DIMENSION_LABELS"]; ok {
		if len(labels.Space.Shape) != 1 || len(labels.Strings) != rank {
			return nil, &Error{path, m.Base, "DIMENSION_LABELS rank", ErrInvalid}
		}
		for i, label := range labels.Strings {
			info.Axes[i].Label = label
		}
	}
	edges, err := r.scaleEdges(path, o, info)
	if err != nil {
		return nil, err
	}
	// Read only adjacent lists, once each. Never recursively follow cycles.
	neighbors := make(map[*Object]string)
	for edge, targetPath := range edges {
		neighbor := edge.scale
		if info.IsScale {
			neighbor = edge.data
		}
		neighbors[neighbor] = targetPath
	}
	for neighbor, targetPath := range neighbors {
		back, err := r.scaleEdges(targetPath, neighbor, nil)
		if err != nil {
			return nil, err
		}
		for b := range back {
			if b.data == o || b.scale == o {
				if _, ok := edges[b]; !ok {
					return nil, &Error{path, m.Base, fmt.Sprintf("unexpected reciprocal scale link to %s axis %d", targetPath, b.axis), ErrInvalid}
				}
				delete(edges, b)
			}
		}
	}
	for edge, target := range edges {
		return nil, &Error{path, m.Base, fmt.Sprintf("missing reciprocal scale link to %s axis %d", target, edge.axis), ErrInvalid}
	}
	return info, nil
}

// A scale has a compound REFERENCE_LIST of (dataset, dimension). A regular
// dataset has one VLEN of object references per axis in DIMENSION_LIST.
func (r *reader) scaleEdges(path string, o *Object, info *DimensionScales) (map[scaleEdge]string, error) {
	reverse := isScale(o)
	name, other := "DIMENSION_LIST", "REFERENCE_LIST"
	if reverse {
		name, other = other, name
	}
	fail := func(reason string) error { return &Error{path, r.Base, reason, ErrInvalid} }
	if _, ok := o.Attributes[other]; ok {
		return nil, fail("unexpected " + other)
	}
	a, ok := o.Attributes[name]
	if !ok {
		return nil, nil
	}
	if len(a.Space.Shape) != 1 {
		return nil, fail(name + " rank")
	}
	edges := make(map[scaleEdge]string)
	add := func(target string, axis int) error {
		// A short VLEN descriptor can expand to a large number of edges.
		// Bound the traversal state as well as the underlying heap reads.
		const edgeBytes = 64
		if r.remaining < edgeBytes || uint64(len(edges)+1) > r.Limit/edgeBytes {
			return &Error{path, r.Base, "dimension scale attachments", ErrLimit}
		}
		r.remaining -= edgeBytes
		to, err := r.Lookup(target)
		if target == "" || err != nil || to.Dataset == nil || to.Dataset.Space.Null || isScale(to) == reverse {
			return fail(name + " invalid target " + target)
		}
		e := scaleEdge{o, to, axis}
		if reverse {
			e.data, e.scale = to, o
		}
		if axis < 0 || axis >= len(e.data.Dataset.Space.Shape) {
			return fail(name + " invalid axis")
		}
		if _, ok := edges[e]; ok {
			return fail(name + " duplicate attachment")
		}
		edges[e] = target
		return nil
	}
	if !reverse {
		if a.Type.Class != "vlen" || a.Type.Base.Class != "reference" || a.Space.Shape[0] != uint64(len(o.Dataset.Space.Shape)) {
			return nil, fail("DIMENSION_LIST type or rank")
		}
		v, err := r.readAttribute(path, name)
		if err != nil {
			return nil, err
		}
		for i, seq := range v.Sequences {
			for _, target := range seq.References {
				if err := add(target, i); err != nil {
					return nil, err
				}
			}
			if info != nil {
				info.Axes[i].Scales = seq.References
			}
		}
		return edges, nil
	}
	if a.Type.Class != "compound" || len(a.Type.Fields) != 2 {
		return nil, fail("REFERENCE_LIST type")
	}
	v, err := r.readAttribute(path, name)
	if err != nil {
		return nil, err
	}
	ds, err := v.Field("dataset")
	if err != nil || ds.Type.Class != "reference" {
		return nil, fail("REFERENCE_LIST dataset")
	}
	dims, err := v.Field("dimension")
	if err != nil || dims.Type.Size != 4 || dims.Type.Class != "uint" && dims.Type.Class != "int" {
		return nil, fail("REFERENCE_LIST dimension")
	}
	dims.Type.Class = "uint"
	index, err := Numbers[uint32](dims)
	if err != nil || len(index) != len(ds.References) {
		return nil, fail("REFERENCE_LIST extent")
	}
	for i, target := range ds.References {
		if err := add(target, int(index[i])); err != nil {
			return nil, err
		}
	}
	return edges, nil
}
