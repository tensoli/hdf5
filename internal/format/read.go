package format

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"strings"
)

// Selection describes a rectangular, optionally strided selection. A nil
// selection reads the entire dataset. Count is in elements, not bytes.
type Selection struct{ Start, Count, Stride []uint64 }

// Values holds packed elements in their original byte order. Variable holds
// strings and byte sequences. Other VLENs have one rank-one Values per
// element in Sequences, including zero-length elements.
type Values struct {
	Type      Datatype
	Shape     []uint64
	Raw       []byte
	Variable  [][]byte
	Sequences []Values
	// References holds absolute hard-link paths in element and field order.
	// The empty string denotes a null object reference.
	References []string
}

// Lookup resolves local hard and soft links. Soft targets are relative to
// their containing group unless absolute. External files are never opened.
func (m *Metadata) Lookup(path string) (*Object, error) {
	o := m.Objects[m.Root]
	left := strings.TrimLeft(path, "/")
	hops := 0
	for left != "" {
		name, rest, _ := strings.Cut(left, "/")
		left = rest
		if name == "" || name == "." {
			continue
		}
		link, ok := o.Links[name]
		if !ok {
			return nil, ErrInvalid
		}
		if link.External != "" {
			return nil, ErrUnsupported
		}
		if link.Soft != "" {
			hops++
			if hops > 32 || len(link.Soft)+len(left) > 65536 {
				return nil, ErrLimit
			}
			if strings.HasPrefix(link.Soft, "/") {
				o = m.Objects[m.Root]
			}
			left = link.Soft + "/" + left
			continue
		}
		o = m.Objects[link.Address]
		if o == nil {
			return nil, ErrInvalid
		}
	}
	return o, nil
}

func selection(space Dataspace, sel *Selection) (Selection, error) {
	rank := len(space.Shape)
	s := Selection{Start: make([]uint64, rank), Count: space.Shape, Stride: make([]uint64, rank)}
	for i := range s.Stride {
		s.Stride[i] = 1
	}
	if sel != nil {
		s.Start, s.Count = sel.Start, sel.Count
		if sel.Stride != nil {
			s.Stride = sel.Stride
		}
	}
	if len(s.Start) != rank || len(s.Count) != rank || len(s.Stride) != rank {
		return s, ErrInvalid
	}
	for i, n := range s.Count {
		start, step, extent := s.Start[i], s.Stride[i], space.Shape[i]
		if step == 0 || start > extent || n != 0 && (start == extent || n-1 > (extent-start-1)/step) {
			return s, ErrInvalid
		}
	}
	return s, nil
}

// Preview returns the descriptor alone for large or non-scalar element
// types. The caller controls presentation and the inline element threshold.
func (m *Metadata) Preview(src Source, path string, elements, budget uint64) (*Dataset, *Values, error) {
	o, err := m.Lookup(path)
	if err != nil {
		return nil, nil, err
	}
	ds := o.Dataset
	if ds == nil {
		return nil, nil, ErrInvalid
	}
	switch ds.Type.Class {
	case "uint", "int", "float", "string":
	default:
		return ds, nil, nil
	}
	if ds.Space.Null {
		return ds, nil, nil
	}
	if _, err := ByteSize(1, ds.Space.Shape, elements); err != nil {
		return ds, nil, nil
	}
	if _, err := ByteSize(ds.Type.Size, ds.Space.Shape, src.Limit); err != nil {
		return ds, nil, nil
	}
	v, err := m.Read(src, path, nil, budget)
	return ds, v, err
}

// Read uses the same file snapshot as Inspect. Source.Limit bounds the
// returned packed buffer and each chunk; budget bounds aggregate file I/O.
func (m *Metadata) Read(src Source, path string, sel *Selection, budget uint64) (*Values, error) {
	o, err := m.Lookup(path)
	if err != nil {
		return nil, &Error{path, m.Base, "lookup", err}
	}
	ds := o.Dataset
	if ds == nil || src.Size < m.End {
		return nil, &Error{path, m.Base, "read dataset", ErrInvalid}
	}
	src.Size = m.End
	r := reader{Source: src, Metadata: *m, remaining: budget, heaps: make(map[uint64]map[uint64][]byte)}
	v, err := r.read(path, ds, sel)
	if err != nil {
		var located *Error
		if errors.As(err, &located) {
			return nil, err
		}
		offset := m.Base
		if ds.Address < m.End-m.Base {
			offset += ds.Address
		}
		return nil, &Error{path, offset, "read dataset", err}
	}
	return v, nil
}

func (r *reader) read(path string, ds *Dataset, sel *Selection) (*Values, error) {
	s, err := selection(ds.Space, sel)
	if err != nil {
		return nil, err
	}
	v := &Values{Type: ds.Type, Shape: slices.Clone(s.Count)}
	if ds.Space.Null {
		return v, nil
	}
	size, err := ByteSize(ds.Type.Size, s.Count, r.Limit)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		return v, nil
	}
	unallocated := ds.Address == Undefined && (ds.Layout == "contiguous" || ds.Layout == "chunked")
	if unallocated && uint64(size) > r.remaining {
		return nil, ErrLimit
	}
	v.Raw = make([]byte, size)
	if unallocated {
		err = r.fillData(ds, v.Raw)
	} else {
		err = r.readSelection(path, ds, s, v.Raw)
	}
	if err != nil {
		return nil, err
	}
	limit := min(r.Limit, r.remaining)
	addr := r.Base
	if ds.Address < r.End-r.Base {
		addr += ds.Address
	}
	if err := r.resolveValues(path, v, &limit, addr); err != nil {
		return nil, err
	}
	return v, nil
}

type readRegion struct {
	shape, start, first, end, pos []uint64
}

func (r *reader) readSelection(path string, ds *Dataset, s Selection, raw []byte) error {
	rank := len(s.Count)
	region := readRegion{
		shape: ds.Space.Shape, start: make([]uint64, rank),
		first: make([]uint64, rank), end: s.Count, pos: make([]uint64, rank),
	}
	if ds.Layout != "chunked" {
		return r.readRegion(path, ds, s, raw, nil, region)
	}
	size, err := ByteSize(ds.Type.Size, ds.Chunks, r.Limit)
	if err != nil {
		return err
	}
	cr := chunkReader{r: r, path: path, ds: ds, size: size}
	region.shape = ds.Chunks
	region.end = make([]uint64, rank)
	start, first, end := region.start, region.first, region.end
	for {
		for i, width := range ds.Chunks {
			x := s.Start[i] + first[i]*s.Stride[i]
			start[i] = x - x%width
			end[i] = first[i] + min(s.Count[i]-first[i], 1+(width-1-x%width)/s.Stride[i])
		}
		chunk, err := cr.load(start)
		if err != nil {
			return err
		}
		if err := r.readRegion(path, ds, s, raw, chunk, region); err != nil {
			return err
		}
		i := rank - 1
		for i >= 0 && end[i] == s.Count[i] {
			first[i] = 0
			i--
		}
		if i < 0 {
			return nil
		}
		first[i] = end[i]
	}
}

func (r *reader) readRegion(path string, ds *Dataset, s Selection, raw, chunk []byte, region readRegion) error {
	first, end, pos := region.first, region.end, region.pos
	rank := len(pos)
	copy(pos, first)
	for {
		run := uint64(1)
		if rank > 0 && s.Stride[rank-1] == 1 {
			run = end[rank-1] - pos[rank-1]
		}
		var index, out uint64
		for i, n := range region.shape {
			x := s.Start[i] + pos[i]*s.Stride[i] - region.start[i]
			out = out*s.Count[i] + pos[i]
			if index > (math.MaxUint64-x)/n {
				return ErrLimit
			}
			index = index*n + x
		}
		if index > math.MaxUint64/ds.Type.Size {
			return ErrLimit
		}
		offset, n := index*ds.Type.Size, run*ds.Type.Size
		out *= ds.Type.Size
		var data []byte
		switch ds.Layout {
		case "chunked":
			if chunk != nil {
				data = chunk[offset : offset+n]
			}
		case "compact", "contiguous":
			if offset > ds.Size || n > ds.Size-offset {
				return ErrInvalid
			}
			if ds.Layout == "compact" {
				data = ds.Compact[offset : offset+n]
			} else {
				if offset > Undefined-ds.Address {
					return ErrLimit
				}
				b := r.block(path, ds.Address+offset, n)
				if b.err != nil {
					return b.err
				}
				data = b.Data
			}
		default:
			return ErrUnsupported
		}
		if data == nil {
			if err := r.fillData(ds, raw[out:out+n]); err != nil {
				return err
			}
		} else {
			copy(raw[out:], data)
		}
		for i := rank - 1; ; i-- {
			if i < 0 {
				return nil
			}
			pos[i] += run
			if pos[i] < end[i] {
				break
			}
			pos[i] = first[i]
			run = 1
		}
	}
}

// Field projects a fixed-size compound member without Go struct padding.
func (v *Values) Field(name string) (*Values, error) {
	for _, f := range v.Type.Fields {
		if f.Name != name {
			continue
		}
		if f.Type.Variable || f.Type.Class == "vlen" {
			return nil, ErrUnsupported
		}
		out := &Values{Type: f.Type, Shape: v.Shape}
		first, count, stride := 0, 0, 0
		if len(v.References) != 0 {
			for _, member := range v.Type.Fields {
				n := referenceCount(member.Type)
				if member.Name == name {
					first, count = stride, n
				}
				stride += n
			}
		}
		for data := v.Raw; len(data) > 0; data = data[v.Type.Size:] {
			out.Raw = append(out.Raw, data[f.Offset:f.Offset+f.Type.Size]...)
			if count != 0 {
				if first+count > len(v.References) {
					return nil, ErrInvalid
				}
				out.References = append(out.References, v.References[first:first+count]...)
				first += stride
			}
		}
		return out, nil
	}
	return nil, ErrInvalid
}

func (v *Values) Strings() ([]string, error) {
	if v.Type.Class != "string" {
		return nil, ErrInvalid
	}
	var result []string
	for data := v.Raw; len(data) > 0; data = data[v.Type.Size:] {
		b := data[:v.Type.Size]
		if v.Type.Variable {
			b = v.Variable[len(result)]
		}
		text, err := v.Type.text(b)
		if err != nil {
			return nil, err
		}
		result = append(result, text)
	}
	return result, nil
}

type Number interface {
	uint8 | uint16 | uint32 | uint64 | int8 | int16 | int32 | int64 | float32 | float64
}

// Numbers requires an exact storage type. In particular, large uint64
// offsets are never converted through float64.
func Numbers[T Number](v *Values) ([]T, error) {
	var zero T
	class := "uint"
	switch any(zero).(type) {
	case int8, int16, int32, int64:
		class = "int"
	case float32, float64:
		class = "float"
	}
	width := binary.Size(zero)
	if class != v.Type.Class || uint64(width) != v.Type.Size || len(v.Raw)%width != 0 {
		return nil, ErrInvalid
	}
	var order binary.ByteOrder = binary.LittleEndian
	if v.Type.BigEndian {
		order = binary.BigEndian
	}
	out := make([]T, len(v.Raw)/width)
	_, err := binary.Decode(v.Raw, order, out)
	return out, err
}
