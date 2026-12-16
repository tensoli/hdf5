package inspect

import (
	"fmt"
	"math"
	"math/big"
	"strconv"

	"github.com/tensoli/hdf5/internal/format"
)

// AxisSummary describes one attachment. Unscaled dimensions still have
// an index and length. HDF5 permits several scales and differing extents.
type AxisSummary struct {
	Axis       int      `json:"axis"`
	Label      string   `json:"label,omitempty" yaml:",omitempty"`
	Dataset    string   `json:"dataset,omitempty" yaml:",omitempty"`
	Dtype      string   `json:"dtype,omitempty" yaml:",omitempty"`
	Length     uint64   `json:"length"`
	ScaleShape []uint64 `json:"scale_shape,omitempty" yaml:"scale_shape,omitempty"`
	Units      string   `json:"units,omitempty" yaml:",omitempty"`
	Min        any      `json:"min,omitempty" yaml:",omitempty"`
	Max        any      `json:"max,omitempty" yaml:",omitempty"`
	Step       any      `json:"step,omitempty" yaml:",omitempty"`
	StepMin    any      `json:"step_min,omitempty" yaml:"step_min,omitempty"`
	StepMax    any      `json:"step_max,omitempty" yaml:"step_max,omitempty"`
}

// ScaleSummaries is local to one inspection. Recursive info can encounter
// the same coordinate stream on many different measurement datasets.
type ScaleSummaries map[*format.Object]AxisSummary

func (cache ScaleSummaries) Axes(f *File, p string, ds *format.Dataset) ([]AxisSummary, error) {
	rows := make([]AxisSummary, 0, len(ds.Space.Shape))
	if ds.Space.Null || len(ds.Space.Shape) == 0 {
		return rows, nil
	}
	budget := uint64(Budget)
	info, err := f.DimensionScales(f.Source, p, &budget)
	if err != nil {
		return nil, err
	}
	for i, axis := range info.Axes {
		length := ds.Space.Shape[i]
		if len(axis.Scales) == 0 {
			rows = append(rows, AxisSummary{Axis: i, Label: axis.Label, Length: length})
		}
		for _, name := range axis.Scales {
			o, err := f.Lookup(name)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			s, ok := cache[o]
			if !ok {
				s.Dtype = Label(o.Dataset.Type)
				if units := o.Attributes["units"].Strings; len(units) == 1 {
					s.Units = units[0]
				}
				if len(o.Dataset.Space.Shape) == 1 {
					if err := s.summarize(f, name, o.Dataset); err != nil {
						return nil, fmt.Errorf("%s: %w", name, err)
					}
				}
				cache[o] = s
			}
			s.Axis, s.Label, s.Length, s.Dataset = i, axis.Label, length, name
			if shape := o.Dataset.Space.Shape; len(shape) != 1 || shape[0] != length {
				s.ScaleShape = shape
			}
			rows = append(rows, s)
		}
	}
	return rows, nil
}

func (s *AxisSummary) summarize(f *File, p string, ds *format.Dataset) error {
	switch s.Dtype {
	case "float32":
		return floatAxis[float32](s, f, p, ds, 1.0/(1<<23))
	case "float64":
		return floatAxis[float64](s, f, p, ds, 1.0/(1<<52))
	case "int8":
		return integerAxis[int8](s, f, p, ds)
	case "int16":
		return integerAxis[int16](s, f, p, ds)
	case "int32":
		return integerAxis[int32](s, f, p, ds)
	case "int64":
		return integerAxis[int64](s, f, p, ds)
	case "uint8":
		return integerAxis[uint8](s, f, p, ds)
	case "uint16":
		return integerAxis[uint16](s, f, p, ds)
	case "uint32":
		return integerAxis[uint32](s, f, p, ds)
	case "uint64":
		return integerAxis[uint64](s, f, p, ds)
	}
	return nil
}

func visitAxis[T format.Number](f *File, p string, ds *format.Dataset, visit func(T)) error {
	return f.Scan(p, ds, func(_ *format.Selection, v *format.Values) error {
		xs, err := format.Numbers[T](v)
		if err != nil {
			return err
		}
		for _, x := range xs {
			visit(x)
		}
		return nil
	})
}

// Keep integer coordinates exact even above 2^53. The signed difference
// between two 64-bit coordinates may itself require 65 bits.
func integerAxis[T int8 | int16 | int32 | int64 | uint8 | uint16 | uint32 | uint64](s *AxisSummary, f *File, p string, ds *format.Dataset) error {
	var prev, lo, hi T
	var delta, small, large big.Int
	n := 0
	err := visitAxis(f, p, ds, func(x T) {
		if n == 0 {
			lo, hi = x, x
		} else {
			lo, hi = min(lo, x), max(hi, x)
			if x < prev {
				delta.SetUint64(uint64(prev) - uint64(x))
				delta.Neg(&delta)
			} else {
				delta.SetUint64(uint64(x) - uint64(prev))
			}
			if n == 1 || delta.Cmp(&small) < 0 {
				small.Set(&delta)
			}
			if n == 1 || delta.Cmp(&large) > 0 {
				large.Set(&delta)
			}
		}
		prev = x
		n++
	})
	if n > 0 {
		s.Min, s.Max = lo, hi
	}
	if n > 1 {
		number := func(d *big.Int) any {
			if d.IsInt64() {
				return d.Int64()
			}
			if d.IsUint64() {
				return d.Uint64()
			}
			return d
		}
		if small.Cmp(&large) == 0 {
			s.Step = number(&small)
		} else {
			s.Step, s.StepMin, s.StepMax = "variable", number(&small), number(&large)
		}
	}
	return err
}

func floatAxis[T float32 | float64](s *AxisSummary, f *File, p string, ds *format.Dataset, eps float64) error {
	var lo, hi, first, prev, small, large float64
	var n uint64
	incomplete := false
	err := visitAxis(f, p, ds, func(raw T) {
		x := float64(raw)
		if math.IsNaN(x) || math.IsInf(x, 0) {
			incomplete = true
			return
		}
		if n == 0 {
			lo, hi, first = x, x, x
		} else {
			lo, hi = min(lo, x), max(hi, x)
			d := x - prev
			if n == 1 {
				small, large = d, d
			}
			small, large = min(small, d), max(large, d)
		}
		n++
		prev = x
	})
	if n > 0 {
		s.Min, s.Max = T(lo), T(hi)
	}
	if err != nil || n < 2 || incomplete || math.IsInf(small, 0) || math.IsInf(large, 0) {
		return err
	}
	// Subtraction magnifies the rounding error in the stored coordinates.
	// Limit tolerance relative to spacing so repeats or reversals stay visible.
	noise := eps * max(math.Abs(lo), math.Abs(hi))
	if large-small <= min(2*noise, 0.01*math.Abs(small)) {
		step := (prev - first) / float64(n-1)
		if math.IsInf(step, 0) {
			step = small
		}
		s.Step = cleanDelta(step, noise/float64(n-1))
	} else {
		s.Step = "variable"
		s.StepMin, s.StepMax = cleanDelta(small, noise), cleanDelta(large, noise)
	}
	return nil
}

// Suppress subtraction noise only when a simpler decimal is within the
// coordinate precision. Never round a small, nonzero interval to zero.
func cleanDelta(d, noise float64) float64 {
	if noise == 0 || d == 0 {
		return d
	}
	digits := max(0, int(math.Floor(-math.Log10(noise))))
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(d, 'f', digits, 64), 64)
	if rounded != 0 && math.Abs(rounded-d) <= noise {
		return rounded
	}
	return d
}
