package cli

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
)

type plotOptions struct {
	width, height                     int
	ascii                             bool
	color, scale, reduce, slice, x, y string
}

type plotAxis struct {
	size, start, count, step uint64
	label, path              string
	rate                     float64
	values                   []float64
}

type plotData struct {
	file                       *inspect.File
	path, dtype, units, detail string
	axes                       []plotAxis
	sel                        *format.Selection
	// A packed series has one physical offset per logical row.
	offsets   []uint64
	transpose bool
}

func numeric(t format.Datatype) bool {
	return t.Class == "float" || t.Class == "uint" || t.Class == "int"
}

func selection(expr string, shape []uint64) (*format.Selection, error) {
	if expr == "" {
		expr = strings.Repeat(":,", len(shape)-1) + ":"
	}
	s, err := inspect.Selection(expr, shape)
	if err == nil && slices.Contains(s.Count, uint64(0)) {
		return nil, fmt.Errorf("empty plot selection")
	}
	return s, err
}

func (d *plotData) dataset(o *format.Object, expr string) error {
	ds := o.Dataset
	if ds == nil || !numeric(ds.Type) || len(ds.Space.Shape) == 0 {
		return fmt.Errorf("expected a numeric array")
	}
	s, err := selection(expr, ds.Space.Shape)
	if err != nil {
		return err
	}
	d.sel = s
	d.dtype = inspect.Label(ds.Type)
	budget := uint64(inspect.Budget)
	info, err := d.file.DimensionScales(d.file.Source, d.path, &budget)
	if err != nil {
		return err
	}
	for i, dim := range info.Axes {
		a := plotAxis{size: ds.Space.Shape[i], start: s.Start[i], count: s.Count[i], step: s.Stride[i], label: dim.Label}
		if len(dim.Scales) > 0 {
			a.path = dim.Scales[0]
		}
		d.axes = append(d.axes, a)
	}
	if units := o.Attributes["units"].Strings; len(units) == 1 {
		d.units = units[0]
	}
	return d.instrumentAxes(o)
}

func (d *plotData) coordinates(a *plotAxis, override string) error {
	if override != "" {
		a.path = override
		a.label = ""
		a.values = nil
		a.rate = 0
	}
	if a.path == "" {
		return nil
	}
	o, err := d.file.Lookup(a.path)
	if !strings.HasPrefix(a.path, "/") || err != nil || o.Dataset == nil || !numeric(o.Dataset.Type) || !slices.Equal(o.Dataset.Space.Shape, []uint64{a.size}) {
		return fmt.Errorf("%s: expected numeric coordinate vector of length %d", a.path, a.size)
	}
	if a.label == "" {
		a.label = a.path
		if u := o.Attributes["units"].Strings; len(u) == 1 {
			a.label = u[0]
		}
	}
	return nil
}

// Read only coordinate labels needed for ticks and the peak.
func (a plotAxis) at(f *inspect.File, i uint64) (float64, error) {
	idx := a.start + i*a.step
	switch {
	case a.path != "":
		v, err := f.Metadata.Read(f.Source, a.path, vector(idx, 1, 1), inspect.Budget)
		if err != nil {
			return 0, err
		}
		ns, err := inspect.Floats(v)
		if err != nil {
			return 0, err
		}
		return ns[0], nil
	case a.values != nil:
		return a.values[idx], nil
	case a.rate > 0:
		return float64(idx) / a.rate, nil
	default:
		return float64(idx), nil
	}
}

func vector(start, count, step uint64) *format.Selection {
	return &format.Selection{Start: []uint64{start}, Count: []uint64{count}, Stride: []uint64{step}}
}

type plotBin struct {
	n     uint64
	value float64
}

func (b *plotBin) add(v float64, reduce string) {
	b.n++
	switch {
	case b.n == 1:
		b.value = v
	case reduce == "min":
		b.value = min(b.value, v)
	case reduce == "max":
		b.value = max(b.value, v)
	default:
		n := float64(b.n)
		b.value = b.value*((n-1)/n) + v/n
	}
}

type chart struct {
	plotOptions
	x, y         plotAxis
	bins         []plotBin
	peakX, peakY uint64
	peak, lo, hi float64
	colors       int
}

func (c *chart) aggregate(d *plotData) error {
	rows := c.height
	if c.y.count == 1 {
		rows = 1
	}
	c.bins = make([]plotBin, c.width*rows)
	c.peak = math.Inf(-1)
	o, err := d.file.Lookup(d.path)
	if err != nil {
		return err
	}
	var index uint64
	cols := c.x.count
	if d.transpose {
		cols = c.y.count
	}
	visit := func(_ *format.Selection, v *format.Values) error {
		ns, err := inspect.Floats(v)
		if err != nil {
			return err
		}
		for _, n := range ns {
			x, y := index%cols, index/cols
			index++
			if d.transpose {
				x, y = y, x
			}
			if math.IsNaN(n) || math.IsInf(n, 0) {
				continue
			}
			if n > c.peak {
				c.peak, c.peakX, c.peakY = n, x, y
			}
			bx := x * uint64(c.width) / c.x.count
			by := y * uint64(c.height) / c.y.count
			c.bins[int(by)*c.width+int(bx)].add(n, c.reduce)
		}
		return nil
	}
	if d.offsets == nil {
		err = d.file.ScanSelection(d.path, o.Dataset, d.sel, visit)
	} else {
		samples := d.axes[1]
		for _, offset := range d.offsets {
			row := vector(offset+samples.start, samples.count, samples.step)
			err = d.file.ScanSelection(d.path, o.Dataset, row, visit)
			if err != nil {
				break
			}
		}
	}
	if err != nil {
		return err
	}
	if math.IsInf(c.peak, -1) {
		return fmt.Errorf("no finite values")
	}
	c.lo, c.hi = math.Inf(1), math.Inf(-1)
	for _, b := range c.bins {
		if b.n > 0 {
			c.lo = min(c.lo, b.value)
			c.hi = max(c.hi, b.value)
		}
	}
	if c.scale == "" {
		c.scale = "linear"
		if c.y.count > 1 && (c.lo >= 0 || d.transpose) {
			c.scale = "log"
		}
	}
	return nil
}

func (a *app) plot(args []string, opts plotOptions) error {
	if a.json || !slices.Contains([]string{"", "log", "linear", "sqrt"}, opts.scale) ||
		!slices.Contains([]string{"max", "mean", "min"}, opts.reduce) ||
		!slices.Contains([]string{"auto", "always", "never"}, opts.color) {
		return fmt.Errorf("invalid plot options; see hdf5 help plot")
	}
	if opts.width < 0 || opts.width > 4096 || opts.height < 0 || opts.height > 1024 {
		return fmt.Errorf("plot size exceeds 0..4096 columns or 0..1024 rows")
	}
	f, err := inspect.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	p := args[1]
	o, err := f.Lookup(p)
	if err != nil || !strings.HasPrefix(p, "/") {
		return fmt.Errorf("%s: expected absolute dataset path", p)
	}
	d := plotData{file: f, path: p}
	if o.Links != nil && strings.HasSuffix(p, "/continuum") {
		err = d.continuum(opts.slice)
	} else {
		err = d.dataset(o, opts.slice)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	var axes []plotAxis
	for _, axis := range d.axes {
		if axis.count > 1 {
			axes = append(axes, axis)
		}
	}
	if len(axes) == 0 {
		axes = append(axes, d.axes[len(d.axes)-1])
	}
	if len(axes) > 2 {
		return fmt.Errorf("%s: use --slice to select one or two varying axes", p)
	}
	c := chart{plotOptions: opts, x: axes[len(axes)-1], y: plotAxis{count: 1}}
	if len(axes) == 2 {
		c.y = axes[0]
		if d.transpose {
			c.x, c.y = c.y, c.x
		}
		if err = d.coordinates(&c.y, opts.y); err != nil {
			return err
		}
	} else {
		d.transpose = false
		if opts.y != "" {
			return fmt.Errorf("--y requires a heatmap")
		}
	}
	if err = d.coordinates(&c.x, opts.x); err != nil {
		return err
	}
	c.fit(a)
	if c.width*c.height > 1<<20 {
		return fmt.Errorf("plot exceeds one million display cells")
	}
	if _, err = format.ByteSize(1, []uint64{c.x.count, c.y.count}, math.MaxUint64/4096); err != nil {
		return err
	}
	if err = c.aggregate(&d); err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	return c.render(a.out, &d, p)
}
