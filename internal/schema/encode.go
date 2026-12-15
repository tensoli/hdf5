package schema

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/tensoli/hdf5/internal/format"
)

// Flatten exactly the dataspace rank; arrays and sequences inside an
// individual element belong to the datatype, not the surrounding shape.
func encodeInput(dt format.Datatype, x any, rank int) (*format.Values, error) {
	v := &format.Values{Type: dt, Shape: []uint64{}}
	var items []any
	var visit func(any, int) error
	visit = func(x any, axis int) error {
		if axis == rank {
			items = append(items, x)
			return nil
		}
		list, ok := x.([]any)
		if !ok {
			return fmt.Errorf("expected array at axis %d", axis)
		}
		if len(v.Shape) == axis {
			v.Shape = append(v.Shape, uint64(len(list)))
		} else if v.Shape[axis] != uint64(len(list)) {
			return fmt.Errorf("ragged array at axis %d", axis)
		}
		for _, item := range list {
			if err := visit(item, axis+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(x, 0); err != nil {
		return nil, err
	}
	n, err := format.ByteSize(dt.Size, v.Shape, 64<<20)
	if err != nil {
		return nil, err
	}
	if dt.Variable || dt.Class == "vlen" {
		if _, err := format.AllocateSequences(v, len(items), 64<<20); err != nil {
			return nil, err
		}
	} else {
		v.Raw = make([]byte, 0, n)
	}
	for i, item := range items {
		switch {
		case dt.Variable:
			b, err := literal(dt, item)
			if err != nil {
				return nil, fmt.Errorf("expected string: %w", err)
			}
			v.Variable[i] = b
		case dt.Class == "vlen":
			child, err := encodeInput(*dt.Base, item, 1)
			if err != nil {
				return nil, err
			}
			if v.Sequences != nil {
				v.Sequences[i] = *child
			} else {
				v.Variable[i] = child.Raw
			}
		case dt.Class == "reference":
			target, ok := item.(string)
			if !ok && item != nil {
				return nil, fmt.Errorf("expected reference path or null")
			}
			v.References = append(v.References, target)
		default:
			b, err := encodeFixed(dt, item)
			if err != nil {
				return nil, fmt.Errorf("element %d: %w", i, err)
			}
			v.Raw = append(v.Raw, b...)
		}
	}
	return v, format.CheckValues(v, 64<<20)
}
func encodeFixed(t format.Datatype, x any) ([]byte, error) {
	if t.Variable || t.Size > 64<<20 {
		return nil, format.ErrUnsupported
	}
	switch t.Class {
	case "compound":
		fields := mappingOf(x)
		if len(fields) != len(t.Fields) {
			return nil, fmt.Errorf("expected %d compound fields", len(t.Fields))
		}
		b := make([]byte, t.Size)
		for _, field := range t.Fields {
			item, ok := fields[field.Name]
			if !ok {
				return nil, fmt.Errorf("missing field %q", field.Name)
			}
			buf, err := encodeFixed(field.Type, item)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", field.Name, err)
			}
			copy(b[field.Offset:], buf)
		}
		return b, nil
	case "array":
		v, err := encodeInput(*t.Base, x, len(t.Shape))
		if err != nil {
			return nil, err
		}
		if !slices.Equal(v.Shape, t.Shape) || uint64(len(v.Raw)) != t.Size {
			return nil, format.ErrInvalid
		}
		return v.Raw, nil
	case "opaque":
		text, _ := x.(string)
		b, err := hex.DecodeString(text)
		if err != nil || uint64(len(b)) != t.Size {
			return nil, format.ErrInvalid
		}
		return b, nil
	case "enum":
		return encodeFixed(*t.Base, x)
	}
	switch x.(type) {
	case int, int64, uint64, float64:
		x = json.Number(fmt.Sprint(x))
	}
	return literal(t, x)
}
