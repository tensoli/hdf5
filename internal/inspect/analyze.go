package inspect

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"

	"github.com/tensoli/hdf5/internal/format"
)

// Scan splits selections rather than assuming that a whole row fits in memory.
// Variable-length payloads can exceed the estimate, so retry smaller rectangles.
func (f *File) Scan(p string, ds *format.Dataset, visit func(*format.Selection, *format.Values) error) error {
	return f.ScanSelection(p, ds, nil, visit)
}

// ScanSelection splits a strided selection into bounded, row-major blocks.
func (f *File) ScanSelection(p string, ds *format.Dataset, selection *format.Selection, visit func(*format.Selection, *format.Values) error) error {
	shape := ds.Space.Shape
	sel := &format.Selection{Start: make([]uint64, len(shape)), Count: slices.Clone(shape)}
	if selection != nil {
		sel.Start = slices.Clone(selection.Start)
		sel.Count = slices.Clone(selection.Count)
		sel.Stride = selection.Stride
	}
	var scan func() error
	scan = func() error {
		_, err := format.ByteSize(max(16, ds.Type.Size), sel.Count, 4<<20)
		axis := slices.IndexFunc(sel.Count, func(n uint64) bool { return n > 1 })
		if err == nil || axis < 0 {
			v, e := f.Metadata.Read(f.Source, p, sel, Budget)
			if e == nil {
				return visit(sel, v)
			}
			if axis < 0 || !errors.Is(e, format.ErrLimit) {
				return e
			}
		}
		n := sel.Count[axis]
		sel.Count[axis] = n / 2
		if err := scan(); err != nil {
			return err
		}
		step := uint64(1)
		if len(sel.Stride) != 0 {
			step = sel.Stride[axis]
		}
		sel.Start[axis] += n / 2 * step
		sel.Count[axis] = n - n/2
		err = scan()
		sel.Start[axis] -= n / 2 * step
		sel.Count[axis] = n
		return err
	}
	return scan()
}

func (f *File) Verify() (Map, error) {
	var datasets, attrs int
	err := f.Walk("/", -1, func(p string, o *format.Object, _ string, _ int) error {
		if o == nil {
			return nil
		}
		for _, name := range Keys(o.Attributes) {
			if _, err := f.ReadAttribute(f.Source, p, name, Budget); err != nil {
				return fmt.Errorf("@%s: %w", name, err)
			}
			attrs++
		}
		if o.Dataset == nil {
			return nil
		}
		datasets++
		return f.Scan(p, o.Dataset, func(_ *format.Selection, _ *format.Values) error { return nil })
	})
	return Map{"valid": err == nil, "datasets": datasets, "attributes": attrs}, err
}

// Floats converts a bounded numeric block for statistical or visual analysis.
func Floats(v *format.Values) ([]float64, error) {
	switch Label(v.Type) {
	case "float64":
		return format.Numbers[float64](v)
	case "float32":
		ns, err := format.Numbers[float32](v)
		if err != nil {
			return nil, err
		}
		out := make([]float64, len(ns))
		for i, n := range ns {
			out[i] = float64(n)
		}
		return out, nil
	}
	if v.Type.Class != "int" && v.Type.Class != "uint" {
		return nil, fmt.Errorf("expected numeric values")
	}
	raw, err := Flat(v, nil)
	if err != nil {
		return nil, err
	}
	out := make([]float64, len(raw))
	for i, n := range raw {
		out[i] = reflect.ValueOf(n).Convert(reflect.TypeFor[float64]()).Float()
	}
	return out, nil
}

func (f *File) Stats(p string) (Map, error) {
	o, err := f.Lookup(p)
	if err != nil || o.Dataset == nil {
		return nil, fmt.Errorf("%s: expected numeric dataset", p)
	}
	if !slices.Contains([]string{"int", "uint", "float"}, o.Dataset.Type.Class) {
		return nil, fmt.Errorf("%s: expected numeric datatype", p)
	}
	var n, missing uint64
	var mean, m2, lo, hi float64
	err = f.Scan(p, o.Dataset, func(_ *format.Selection, v *format.Values) error {
		xs, err := Floats(v)
		if err != nil {
			return err
		}
		for _, x := range xs {
			if math.IsNaN(x) || math.IsInf(x, 0) {
				missing++
				continue
			}
			n++
			if n == 1 {
				lo = x
				hi = x
			}
			lo = min(lo, x)
			hi = max(hi, x)
			delta := x - mean
			mean += delta / float64(n)
			m2 += delta * (x - mean)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := Map{"path": p, "count": n, "missing": missing}
	if n != 0 {
		result["min"] = lo
		result["max"] = hi
		result["mean"] = mean
		result["stddev"] = math.Sqrt(m2 / float64(n))
	}
	return result, nil
}

type DiffOptions struct{ Storage, Values, IgnoreDimensions bool }

func (f *File) inventory(opts DiffOptions) (map[string]Map, error) {
	result := map[string]Map{}
	err := f.Walk("/", -1, func(p string, o *format.Object, link string, _ int) error {
		if result[p] != nil {
			return fmt.Errorf("attribute path collision: %s", p)
		}
		if o == nil {
			result[p] = Map{"link": link}
			return nil
		}
		m := Describe(o)
		delete(m, "elements")
		if !opts.Storage {
			delete(m, "storage")
			delete(m, "max_shape")
			delete(m, "byte_order")
		} else if ds := o.Dataset; ds != nil {
			if b := f.ExplicitFill(ds); len(b) > 0 {
				m["fill"] = b
			}
		}
		if opts.IgnoreDimensions {
			delete(m, "shape")
			delete(m, "max_shape")
		}
		result[p] = m
		for _, k := range Keys(o.Attributes) {
			att := o.Attributes[k]
			key := Join(p, "@"+k)
			if result[key] != nil {
				return fmt.Errorf("attribute path collision: %s", key)
			}
			v, err := f.ReadAttribute(f.Source, p, k, Budget)
			if err != nil {
				return err
			}
			value, err := Decode(v, nil)
			if err != nil {
				return fmt.Errorf("@%s: %w", k, err)
			}
			item := Map{"kind": "attribute", "dtype": Type(att.Type), "value": value}
			if !opts.IgnoreDimensions {
				item["shape"] = Space(att.Space)
			}
			result[key] = item
		}
		return nil
	})
	return result, err
}

// Corresponding NaNs compare equal, including in attributes and records.
func equalDecoded(a, b any) bool {
	switch x := a.(type) {
	case float32:
		y, ok := b.(float32)
		return ok && (x == y || math.IsNaN(float64(x)) && math.IsNaN(float64(y)))
	case float64:
		y, ok := b.(float64)
		return ok && (x == y || math.IsNaN(x) && math.IsNaN(y))
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, equalDecoded)
	case Map:
		y, ok := b.(Map)
		return ok && maps.EqualFunc(x, y, equalDecoded)
	default:
		return reflect.DeepEqual(a, b)
	}
}

func equalValues(a, b *format.Values) (bool, error) {
	if reflect.DeepEqual(a.Type, b.Type) && !format.HasHeap(a.Type) && !format.HasReferences(a.Type) && a.Type.Class != "compound" {
		if bytes.Equal(a.Raw, b.Raw) {
			return true, nil
		}
		if a.Type.Class != "array" && !(a.Type.Class == "float" && a.Type.Size >= 4) {
			return false, nil
		}
	}
	x, err := Flat(a, nil)
	if err != nil {
		return false, err
	}
	y, err := Flat(b, nil)
	if err != nil {
		return false, err
	}
	return slices.EqualFunc(x, y, equalDecoded), nil
}

func (f *File) Diff(other *File, opts DiffOptions) (Map, bool, error) {
	if opts.Values && opts.IgnoreDimensions {
		return nil, false, fmt.Errorf("--values requires matching dimensions; omit --ignore-dimensions")
	}
	left, err := f.inventory(opts)
	if err != nil {
		return nil, false, err
	}
	right, err := other.inventory(opts)
	if err != nil {
		return nil, false, err
	}
	added, removed := []string{}, []string{}
	changed := Map{}
	for _, p := range Keys(right) {
		if left[p] == nil {
			added = append(added, p)
		}
	}
	for _, p := range Keys(left) {
		a, b := left[p], right[p]
		if b == nil {
			removed = append(removed, p)
			continue
		}
		delta := Map{}
		for k, x := range a {
			y, ok := b[k]
			if !ok || !equalDecoded(x, y) {
				delta[k] = Map{"before": x, "after": y}
			}
		}
		for k, y := range b {
			if _, ok := a[k]; !ok {
				delta[k] = Map{"before": nil, "after": y}
			}
		}
		if opts.Values && a["kind"] == "dataset" && b["kind"] == "dataset" && delta["shape"] == nil && delta["dtype"] == nil {
			o, err := f.Lookup(p)
			if err != nil {
				return nil, false, err
			}
			err = f.Scan(p, o.Dataset, func(sel *format.Selection, x *format.Values) error {
				y, err := other.Metadata.Read(other.Source, p, sel, Budget)
				if err != nil {
					return err
				}
				same, err := equalValues(x, y)
				if err != nil {
					return err
				}
				if !same {
					delta["values"] = "different"
				}
				return nil
			})
			if err != nil {
				return nil, false, err
			}
		}
		if len(delta) > 0 {
			changed[p] = delta
		}
	}
	return Map{"added": added, "removed": removed, "changed": changed}, len(added)+len(removed)+len(changed) == 0, nil
}
