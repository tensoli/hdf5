package format

import (
	"math"
	"reflect"
)

// Strings and byte sequences retain the original [][]byte representation.
func typedSequence(t Datatype) bool {
	return t.Class == "vlen" && t.Base != nil &&
		(t.Base.Size != 1 || t.Base.Class != "uint" && t.Base.Class != "int")
}

// AllocateSequences bounds the descriptor expansion as well as packed data.
func AllocateSequences(v *Values, count int, limit uint64) (uint64, error) {
	width := reflect.TypeFor[[]byte]().Size()
	typed := typedSequence(v.Type)
	if typed {
		width = reflect.TypeFor[Values]().Size() + 8 // one dimension per child
	}
	n, err := ByteSize(uint64(width), []uint64{uint64(count)}, limit)
	if err != nil {
		return 0, err
	}
	if typed {
		v.Sequences = make([]Values, count)
		for i := range v.Sequences {
			v.Sequences[i] = Values{Type: *v.Type.Base, Shape: []uint64{0}}
		}
	} else {
		v.Variable = make([][]byte, count)
	}
	return uint64(n), nil
}

func (r *reader) resolveValues(path string, v *Values, limit *uint64, offset uint64) error {
	if !v.Type.Variable && v.Type.Class != "vlen" {
		return r.readReferences(path, v, limit, offset)
	}
	// The datatype parser limits nesting. Charge expanded descriptors across
	// the whole tree, including repeated references to the same heap object.
	n, err := AllocateSequences(v, len(v.Raw)/16, min(*limit, r.remaining))
	if err != nil {
		return &Error{path, offset, "sequence allocation", err}
	}
	*limit -= n
	for i := range len(v.Raw) / 16 {
		ref := decoder{Cursor: Cursor{path, r.Base, v.Raw[16*i : 16*i+16]}}
		count, addr, id := ref.uint(4), ref.uint(8), ref.uint(4)
		if count == 0 {
			continue
		}
		if addr < r.End-r.Base {
			ref.Offset = r.Base + addr
		}
		size, err := ByteSize(v.Type.Base.Size, []uint64{count}, r.Limit)
		if err != nil {
			return &Error{path, ref.Offset, "sequence extent", err}
		}
		data := r.heapValue(&ref, addr, id, uint64(size))
		if ref.err != nil {
			return ref.err
		}
		if v.Sequences == nil {
			v.Variable[i] = data
			continue
		}
		child := &v.Sequences[i]
		child.Shape[0], child.Raw = count, data
		if err := r.resolveValues(path, child, limit, ref.Offset); err != nil {
			return err
		}
	}
	return nil
}

// CheckValues preflights the entire value tree before any heap is emitted.
func CheckValues(v *Values, limit uint64) error {
	return checkValues(v, limit, 0)
}

func checkValues(v *Values, limit uint64, depth int) error {
	if depth > 32 {
		return ErrLimit
	}
	n, err := ByteSize(v.Type.Size, v.Shape, limit)
	if err != nil {
		return err
	}
	if !v.Type.Variable && v.Type.Class != "vlen" {
		if len(v.Sequences) != 0 || len(v.Variable) != 0 {
			return ErrInvalid
		}
		if err := checkReferences(v, n); err != nil {
			return err
		}
		if HasHeap(v.Type) {
			for _, x := range v.Raw {
				if x != 0 {
					return ErrUnsupported
				}
			}
		}
		return nil
	}
	if len(v.References) != 0 || v.Type.Size != 16 || v.Type.Class == "vlen" && v.Type.Base == nil {
		return ErrInvalid
	}
	if !typedSequence(v.Type) {
		if len(v.Variable) != n/16 || len(v.Sequences) != 0 {
			return ErrInvalid
		}
		for _, b := range v.Variable {
			if uint64(len(b)) > min(limit, math.MaxUint32) {
				return ErrLimit
			}
		}
		return nil
	}
	if len(v.Sequences) != n/16 || len(v.Variable) != 0 {
		return ErrInvalid
	}
	for i := range v.Sequences {
		child := &v.Sequences[i]
		if len(child.Shape) != 1 || !reflect.DeepEqual(child.Type, *v.Type.Base) {
			return ErrInvalid
		}
		if child.Shape[0] > math.MaxUint32 {
			return ErrLimit
		}
		if err := checkValues(child, limit, depth+1); err != nil {
			return err
		}
	}
	return nil
}
