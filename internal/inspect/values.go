package inspect

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

func Selection(expr string, shape []uint64) (*format.Selection, error) {
	if expr == "" {
		return nil, nil
	}
	parts := strings.Split(expr, ",")
	if len(parts) != len(shape) {
		return nil, fmt.Errorf("expected %d axes", len(shape))
	}
	s := &format.Selection{}
	for i, part := range parts {
		nums := strings.Split(strings.TrimSpace(part), ":")
		bounds := [3]uint64{0, shape[i], 1}
		if len(nums) > 3 || part == "" {
			return nil, format.ErrInvalid
		}
		for j, n := range nums {
			if n == "" {
				continue
			}
			x, err := strconv.ParseUint(n, 10, 64)
			if err != nil {
				return nil, err
			}
			bounds[j] = x
		}
		start, end, step := bounds[0], bounds[1], bounds[2]
		if len(nums) == 1 {
			end = start + 1
		}
		if start > end || end > shape[i] || step == 0 {
			return nil, fmt.Errorf("invalid selection %q on axis %d", part, i)
		}
		var count uint64
		if end > start {
			count = 1 + (end-start-1)/step
		}
		s.Start = append(s.Start, start)
		s.Count = append(s.Count, count)
		s.Stride = append(s.Stride, step)
	}
	return s, nil
}

func numbers[T format.Number](v *format.Values) ([]any, error) {
	x, err := format.Numbers[T](v)
	if err != nil {
		return nil, err
	}
	y := make([]any, len(x))
	for i, n := range x {
		y[i] = n
	}
	return y, nil
}

func Flat(v *format.Values, fields []string) ([]any, error) {
	if v.Type.Size == 0 || uint64(len(v.Raw))/v.Type.Size > 1<<20 {
		return nil, format.ErrLimit
	}
	if len(fields) > 0 && v.Type.Class != "compound" {
		return nil, fmt.Errorf("field selection requires compound values")
	}
	switch Label(v.Type) {
	case "int8":
		return numbers[int8](v)
	case "int16":
		return numbers[int16](v)
	case "int32":
		return numbers[int32](v)
	case "int64":
		return numbers[int64](v)
	case "uint8":
		return numbers[uint8](v)
	case "uint16":
		return numbers[uint16](v)
	case "uint32":
		return numbers[uint32](v)
	case "uint64":
		return numbers[uint64](v)
	case "float32":
		return numbers[float32](v)
	case "float64":
		return numbers[float64](v)
	}
	n := uint64(len(v.Raw)) / v.Type.Size
	out := make([]any, n)
	switch v.Type.Class {
	case "string":
		x, err := v.Strings()
		if err != nil {
			return nil, err
		}
		for i, s := range x {
			out[i] = s
		}
	case "compound":
		if len(fields) == 0 {
			for _, f := range v.Type.Fields {
				fields = append(fields, f.Name)
			}
		}
		if n*uint64(len(fields)) > 1<<20 {
			return nil, format.ErrLimit
		}
		for i := range out {
			out[i] = Map{}
		}
		for _, name := range fields {
			col, err := v.Field(name)
			if err != nil {
				return nil, fmt.Errorf("field %q: %w", name, err)
			}
			x, err := Flat(col, nil)
			if err != nil {
				return nil, err
			}
			for i, val := range x {
				out[i].(Map)[name] = val
			}
		}
	case "reference":
		for i, s := range v.References {
			if s != "" {
				out[i] = s
			}
		}
	case "enum":
		c := *v
		c.Type = *v.Type.Base
		return Flat(&c, nil)
	case "array":
		c := *v
		c.Type = *v.Type.Base
		x, err := Flat(&c, nil)
		if err != nil {
			return nil, err
		}
		for i := range out {
			out[i], err = reshape(&x, v.Type.Shape)
			if err != nil {
				return nil, err
			}
		}
	case "opaque":
		for i := range n {
			out[i] = hex.EncodeToString(v.Raw[i*v.Type.Size : (i+1)*v.Type.Size])
		}
	case "vlen":
		remaining := 1 << 20
		for i, b := range v.Variable {
			remaining -= len(b)
			if remaining < 0 {
				return nil, format.ErrLimit
			}
			x, err := Flat(&format.Values{Type: *v.Type.Base, Raw: b}, nil)
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
		for i := range v.Sequences {
			x, err := Decode(&v.Sequences[i], nil)
			if err != nil {
				return nil, err
			}
			out[i] = x
		}
	default:
		return nil, fmt.Errorf("%s: %w", Label(v.Type), format.ErrUnsupported)
	}
	return out, nil
}

func reshape(x *[]any, shape []uint64) (any, error) {
	if len(shape) == 0 {
		if len(*x) == 0 {
			return nil, format.ErrInvalid
		}
		r := (*x)[0]
		*x = (*x)[1:]
		return r, nil
	}
	if shape[0] > 1<<20 {
		return nil, format.ErrLimit
	}
	y := make([]any, shape[0])
	for i := range y {
		v, err := reshape(x, shape[1:])
		if err != nil {
			return nil, err
		}
		y[i] = v
	}
	return y, nil
}
func Decode(v *format.Values, fields []string) (any, error) {
	if slices.Contains(v.Shape, 0) {
		return []any{}, nil
	}
	x, err := Flat(v, fields)
	if err != nil {
		return nil, err
	}
	if len(x) == 0 {
		return nil, nil
	}
	return reshape(&x, v.Shape)
}

func (f *File) PreviewValue(p string, t format.Datatype, s format.Dataspace, limit uint64) (any, error) {
	if s.Null || slices.Contains(s.Shape, 0) {
		return []any{}, nil
	}
	desc := Label(t) + Shape(s)
	switch t.Class {
	case "uint", "int", "float", "string":
	default:
		return desc, nil
	}
	if Label(t) == "float16" {
		return desc, nil
	}
	if _, err := format.ByteSize(1, s.Shape, min(limit, 1<<20)); err != nil && len(s.Shape) > 0 {
		return desc, nil
	}
	var v *format.Values
	var err error
	if i := strings.LastIndex(p, "/@"); i >= 0 {
		v, err = f.ReadAttribute(f.Source, p[:i], p[i+2:], Budget)
	} else {
		_, v, err = f.Preview(f.Source, p, max(1, limit), Budget)
	}
	if err != nil {
		return nil, err
	}
	if v == nil {
		return desc, nil
	}
	return Decode(v, nil)
}
