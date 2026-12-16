package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
)

type tableOptions struct {
	field, slice, color string
	limit, width        int
	all, types, ascii   bool
	window              int // shell head (positive) or tail (negative)
}

type tableColumn struct {
	name, dtype string
	number      bool
	cells       []string
	width       int
	date        string
}

type tableView struct {
	tableOptions
	title        string
	columns      []tableColumn
	rows, fields uint64
	breakAt      int
}

func (a *app) table(args []string, opts tableOptions) error {
	if a.json {
		return fmt.Errorf("table produces text; use read --json for JSON")
	}
	if opts.limit < 0 || opts.width < 0 || !slices.Contains([]string{"auto", "always", "never"}, opts.color) {
		return fmt.Errorf("invalid table options; see hdf5 help table")
	}
	cols, lines := a.terminal()
	if opts.width == 0 {
		opts.width = cols
	}
	if opts.limit == 0 && !opts.all {
		if opts.types {
			lines--
		}
		opts.limit = max(1, lines-7)
	}
	f, err := a.open(args[0])
	if err != nil {
		return err
	}
	defer a.release(f)
	p := args[1]
	o, err := f.Lookup(p)
	if !strings.HasPrefix(p, "/") || err != nil {
		return fmt.Errorf("%s: expected absolute dataset or group path", p)
	}
	t := tableView{tableOptions: opts, title: p}
	if err = t.load(f, p, o); err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	return t.render(a)
}

func (t *tableView) column(name string, typ format.Datatype) {
	t.columns = append(t.columns, tableColumn{name: name, dtype: inspect.Label(typ), number: numeric(typ) || typ.Class == "enum"})
}

func (t *tableView) load(f *inspect.File, p string, o *format.Object) error {
	var names []string
	if t.field != "" {
		seen := map[string]bool{}
		for _, name := range strings.Split(t.field, ",") {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				return fmt.Errorf("empty or duplicate field %q", name)
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	t.columns = []tableColumn{{name: "#", number: true}}
	var shape []uint64
	ds := o.Dataset
	switch {
	case o.Links != nil:
		if names == nil {
			names = inspect.Keys(o.Links)
		}
		for _, name := range names {
			_, ok := o.Links[name]
			child, err := f.Lookup(inspect.Join(p, name))
			if !ok || err != nil || child.Dataset == nil || len(child.Dataset.Space.Shape) != 1 || child.Dataset.Type.Class == "compound" {
				return fmt.Errorf("%s: expected a vector; select members with --field", name)
			}
			if shape == nil {
				shape = child.Dataset.Space.Shape
			}
			if !slices.Equal(shape, child.Dataset.Space.Shape) {
				return fmt.Errorf("%s: unequal vector lengths; select members with --field", name)
			}
			t.column(name, child.Dataset.Type)
		}
		if len(names) == 0 {
			return fmt.Errorf("empty group")
		}
		t.title += "  group"
	case ds != nil:
		shape = ds.Space.Shape
		if len(shape) < 1 || len(shape) > 2 || ds.Type.Class == "compound" && len(shape) != 1 {
			return fmt.Errorf("expected a vector, matrix or vector of records")
		}
		t.title += "  " + inspect.Label(ds.Type) + inspect.Shape(ds.Space)
		if ds.Type.Class == "compound" {
			types := map[string]format.Datatype{}
			for _, field := range ds.Type.Fields {
				types[field.Name] = field.Type
				if t.field == "" {
					names = append(names, field.Name)
				}
			}
			for _, name := range names {
				typ, ok := types[name]
				if !ok {
					return fmt.Errorf("unknown field %q", name)
				}
				t.column(name, typ)
			}
		} else if len(names) > 0 {
			return fmt.Errorf("--field requires records or a group")
		} else if len(shape) == 1 {
			t.column("value", ds.Type)
		}
	default:
		return fmt.Errorf("expected a dataset or group")
	}
	if desc := o.Attributes["long_name"].Strings; len(desc) == 1 {
		t.title += "  " + desc[0]
	}
	expr := t.slice
	if expr == "" {
		expr = strings.Repeat(":,", len(shape)-1) + ":"
	}
	s, err := inspect.Selection(expr, shape)
	if err != nil {
		return err
	}
	if t.window > 0 {
		s.Count[0] = min(s.Count[0], uint64(t.window))
	} else if t.window < 0 {
		n := min(s.Count[0], uint64(-t.window))
		s.Start[0] += (s.Count[0] - n) * s.Stride[0]
		s.Count[0] = n
	}
	t.rows = s.Count[0]
	t.fields = uint64(len(t.columns) - 1)
	if len(shape) == 2 {
		t.fields = s.Count[1]
		// Even one-character columns require a separator. Avoid reading
		// the far side of a wide matrix for a terminal preview.
		if !t.all {
			s.Count[1] = min(t.fields, uint64(t.width/3+1))
		}
		if s.Count[1] > 1<<16 {
			return fmt.Errorf("too many columns; use --slice")
		}
		for i := range s.Count[1] {
			t.column(strconv.FormatUint(s.Start[1]+i*s.Stride[1], 10), ds.Type)
		}
	}
	if t.fields == 0 {
		return fmt.Errorf("no selected columns")
	}
	show := t.rows
	if !t.all {
		show = min(show, uint64(t.limit))
	}
	if show > (1<<20)/uint64(len(t.columns)-1) {
		return fmt.Errorf("more than 1048576 cells; use --slice or --limit")
	}
	if show == 0 {
		return nil
	}
	if show < t.rows {
		head := (show + 1) / 2
		t.breakAt = int(head)
		s.Count[0] = head
		if err = t.readRows(f, p, ds, s, names); err != nil {
			return err
		}
		if head == show {
			return nil
		}
		s.Start[0] += (t.rows - (show - head)) * s.Stride[0]
		s.Count[0] = show - head
	}
	return t.readRows(f, p, ds, s, names)
}

func (t *tableView) readRows(f *inspect.File, p string, ds *format.Dataset, s *format.Selection, names []string) error {
	for i := range s.Count[0] {
		t.columns[0].cells = append(t.columns[0].cells, strconv.FormatUint(s.Start[0]+i*s.Stride[0], 10))
	}
	if ds == nil {
		for i, name := range names {
			v, err := f.Metadata.Read(f.Source, inspect.Join(p, name), s, inspect.Budget)
			if err != nil {
				return err
			}
			vals, err := inspect.Flat(v, nil)
			if err != nil {
				return err
			}
			for _, x := range vals {
				t.columns[i+1].cells = append(t.columns[i+1].cells, fmt.Sprint(x))
			}
		}
		return nil
	}
	v, err := f.Metadata.Read(f.Source, p, s, inspect.Budget)
	if err != nil {
		return err
	}
	vals, err := inspect.Flat(v, names)
	if err != nil {
		return err
	}
	for i, x := range vals {
		if ds.Type.Class == "compound" {
			for j, name := range names {
				col := &t.columns[j+1]
				col.cells = append(col.cells, fmt.Sprint(x.(inspect.Map)[name]))
			}
		} else {
			col := &t.columns[1+i%(len(t.columns)-1)]
			col.cells = append(col.cells, fmt.Sprint(x))
		}
	}
	return nil
}
