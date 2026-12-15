package cli

import (
	"encoding/csv"
	"fmt"
	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
	"strings"
)

func (a *app) read(args []string) error {
	f, err := inspect.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	p := args[1]
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("expected absolute path")
	}
	var v *format.Values
	if i := strings.LastIndex(p, "/@"); i >= 0 {
		if a.slice != "" {
			return fmt.Errorf("slicing requires a dataset")
		}
		v, err = f.ReadAttribute(f.Source, p[:i], p[i+2:], inspect.Budget)
	} else {
		o, err := f.Lookup(p)
		if err != nil || o.Dataset == nil {
			return fmt.Errorf("%s: expected dataset", p)
		}
		sel, e := inspect.Selection(a.slice, o.Dataset.Space.Shape)
		if e != nil {
			return e
		}
		v, e = f.Metadata.Read(f.Source, p, sel, inspect.Budget)
		if e != nil {
			return e
		}
	}
	if err != nil {
		return err
	}
	var fields []string
	if a.field != "" {
		fields = strings.Split(a.field, ",")
	}
	x, err := inspect.Decode(v, fields)
	if err != nil {
		return err
	}
	switch a.format {
	case "", "yaml", "json":
		return a.emit(x)
	case "csv":
		if a.json || len(v.Shape) > 2 {
			return fmt.Errorf("CSV requires scalar, vector or matrix data without --json")
		}
		w := csv.NewWriter(a.out)
		rows, ok := x.([]any)
		if !ok {
			rows = []any{x}
		}
		if v.Type.Class == "compound" {
			if len(v.Shape) > 1 {
				return fmt.Errorf("expected vector of records")
			}
			if len(fields) == 0 {
				for _, f := range v.Type.Fields {
					fields = append(fields, f.Name)
				}
			}
			if err := w.Write(fields); err != nil {
				return err
			}
		}
		for _, row := range rows {
			var cells []string
			switch r := row.(type) {
			case []any:
				for _, x := range r {
					cells = append(cells, fmt.Sprint(x))
				}
			case inspect.Map:
				for _, k := range fields {
					cells = append(cells, fmt.Sprint(r[k]))
				}
			default:
				cells = []string{fmt.Sprint(r)}
			}
			if err := w.Write(cells); err != nil {
				return err
			}
		}
		w.Flush()
		return w.Error()
	default:
		return fmt.Errorf("unknown format %q", a.format)
	}
}
