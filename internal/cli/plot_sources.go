package cli

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
)

// Keep instrument conventions at the presentation boundary. Attached
// dimension scales take precedence over inferred coordinates.
func (d *plotData) instrumentAxes(o *format.Object) error {
	attr := func(name string) ([]float64, error) {
		v, err := d.file.ReadAttribute(d.file.Source, d.path, name, inspect.Budget)
		if err != nil {
			return nil, err
		}
		return inspect.Floats(v)
	}
	if _, ok := o.Attributes["sample_rate_hz"]; ok && d.axes[0].path == "" {
		rate, err := attr("sample_rate_hz")
		if err != nil {
			return err
		}
		if len(rate) != 1 || !(rate[0] > 0) || math.IsInf(rate[0]*60, 0) {
			return fmt.Errorf("invalid sample_rate_hz")
		}
		d.axes[0].rate, d.axes[0].label = rate[0]*60, "min"
	}
	if _, ok := o.Attributes["center_nm"]; ok {
		center, err := attr("center_nm")
		if err != nil {
			return err
		}
		if len(center) == 1 {
			d.detail = fmt.Sprintf("%.6g nm", center[0])
		}
	}
	if _, ok := o.Attributes["wavelength_nm"]; ok && len(d.axes) == 2 {
		d.transpose = true
		if d.axes[1].path == "" {
			w, err := attr("wavelength_nm")
			if err != nil {
				return err
			}
			if uint64(len(w)) != d.axes[1].size {
				return fmt.Errorf("wavelength_nm length does not match scan width")
			}
			d.axes[1].values, d.axes[1].label = w, "nm"
		}
		if d.axes[0].count == 1 && d.axes[0].rate > 0 {
			d.detail = fmt.Sprintf("%.6g min", float64(d.axes[0].start)/d.axes[0].rate)
		}
	}
	return nil
}

func scanColumn[T format.Number](d *plotData, name string, n uint64, s *format.Selection) ([]T, error) {
	p := inspect.Join(d.path, name)
	o, err := d.file.Lookup(p)
	if err != nil || o.Dataset == nil || !slices.Equal(o.Dataset.Space.Shape, []uint64{n}) {
		return nil, fmt.Errorf("%s: expected vector of length %d", p, n)
	}
	v, err := d.file.Metadata.Read(d.file.Source, p, s, inspect.Budget)
	if err != nil {
		return nil, err
	}
	return format.Numbers[T](v)
}

// Each packed scan stores an offset and count into a typed intensity stream.
// Select rows first so an individual scan can be plotted even when the
// recording changes grid or encoding between scans.
func (d *plotData) continuum(expr string) error {
	o, err := d.file.Lookup(d.path + "/sample_count")
	if err != nil || o.Dataset == nil || len(o.Dataset.Space.Shape) != 1 {
		return fmt.Errorf("expected continuum scan index")
	}
	n := o.Dataset.Space.Shape[0]
	// Determine the selected rows before the width of the grid is known.
	rowExpr, _, ok := strings.Cut(expr, ",")
	if expr != "" && (!ok || rowExpr == "") {
		return fmt.Errorf("expected scan,sample selection")
	}
	rows, err := selection(rowExpr, []uint64{n})
	if err != nil {
		return err
	}
	if rows.Count[0] > 1<<20 {
		return fmt.Errorf("use --slice to select at most 1048576 scans")
	}
	counts, err := scanColumn[uint32](d, "sample_count", n, rows)
	if err != nil {
		return err
	}
	width := uint64(counts[0])
	s, err := selection(expr, []uint64{n, width})
	if err != nil {
		return err
	}
	ids, err := scanColumn[uint64](d, "axis_id", n, rows)
	if err != nil {
		return err
	}
	types, err := scanColumn[uint8](d, "sample_type", n, rows)
	if err != nil {
		return err
	}
	offsets, err := scanColumn[uint64](d, "sample_offset", n, rows)
	if err != nil {
		return err
	}
	stream := ""
	switch types[0] {
	case 1:
		stream = "intensity_u16"
		d.dtype = "uint16"
	case 2:
		stream = "intensity_f32"
		d.dtype = "float32"
	default:
		return fmt.Errorf("unsupported sample_type %d", types[0])
	}
	p := inspect.Join(d.path, stream)
	data, err := d.file.Lookup(p)
	if err != nil || data.Dataset == nil || inspect.Label(data.Dataset.Type) != d.dtype || len(data.Dataset.Space.Shape) != 1 {
		return fmt.Errorf("expected %s vector at %s", d.dtype, p)
	}
	length := data.Dataset.Space.Shape[0]
	for i, offset := range offsets {
		if ids[i] != ids[0] || counts[i] != counts[0] || types[i] != types[0] {
			return fmt.Errorf("mixed scan grids or types; select one scan with --slice")
		}
		if offset > length || width > length-offset {
			return fmt.Errorf("%s: scan %d exceeds stream length", p, s.Start[0]+uint64(i)*s.Stride[0])
		}
	}
	d.offsets = offsets
	time := plotAxis{size: n, start: s.Start[0], count: s.Count[0], step: s.Stride[0], path: d.path + "/retention_time_s", label: "s"}
	mass := plotAxis{size: width, start: s.Start[1], count: s.Count[1], step: s.Stride[1], label: "sample"}
	mz := fmt.Sprintf("/ms/axes/%d/mz", ids[0])
	if axis, e := d.file.Lookup(mz); e == nil && axis.Dataset != nil && slices.Equal(axis.Dataset.Space.Shape, []uint64{width}) {
		mass.path, mass.label = mz, "m/z"
	}
	if time.count == 1 {
		if err = d.coordinates(&time, ""); err != nil {
			return err
		}
		t, err := time.at(d.file, 0)
		if err != nil {
			return err
		}
		d.detail = fmt.Sprintf("scan %d  RT %.6g s", time.start, t)
	}
	d.axes = []plotAxis{time, mass}
	d.path = p
	return nil
}
