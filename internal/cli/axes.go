package cli

import (
	"fmt"
	"strings"

	"github.com/tensoli/hdf5/internal/inspect"
)

func (a *app) axes(args []string) error {
	f, err := a.open(args[0])
	if err != nil {
		return err
	}
	defer a.release(f)
	p := args[1]
	o, err := f.Lookup(p)
	if !strings.HasPrefix(p, "/") || err != nil || o.Dataset == nil {
		return fmt.Errorf("%s: expected absolute dataset path", p)
	}
	ds := o.Dataset
	rows, err := make(inspect.ScaleSummaries).Axes(f, p, ds)
	if err != nil {
		return err
	}
	if a.json {
		return a.emit(object{"path": p, "dtype": inspect.Label(ds.Type), "shape": inspect.Space(ds.Space), "axes": rows})
	}
	t := tableView{
		tableOptions: tableOptions{all: true, color: "auto"},
		title:        p + "  " + inspect.Label(ds.Type) + inspect.Shape(ds.Space),
		columns: []tableColumn{
			{name: "Axis", number: true}, {name: "Label"}, {name: "Dataset"}, {name: "Dtype"},
			{name: "Length", number: true}, {name: "Unit"}, {name: "Min", number: true},
			{name: "Max", number: true}, {name: "Step", number: true},
		},
	}
	if len(rows) == 0 {
		_, err = fmt.Fprintln(a.out, printable(t.title)+"  (no axes)")
		return err
	}
	for _, r := range rows {
		name := r.Dataset
		if len(r.ScaleShape) > 0 {
			name += fmt.Sprintf(" %v", r.ScaleShape)
		}
		step := r.Step
		if r.StepMin != nil {
			step = fmt.Sprintf("variable (%v..%v)", r.StepMin, r.StepMax)
		}
		for i, v := range []any{r.Axis, r.Label, name, r.Dtype, r.Length, r.Units, r.Min, r.Max, step} {
			text := "-"
			if v != nil && v != "" {
				text = fmt.Sprint(v)
			}
			t.columns[i].cells = append(t.columns[i].cells, text)
		}
	}
	// Keep the paths and coordinate bounds visible on smaller terminals.
	cols, _ := a.terminal()
	grid, _ := t.layout()
	needed := len(grid) - 1
	for _, col := range grid {
		needed += col.width
	}
	var notes []string
	if needed > cols {
		for i, r := range rows {
			if r.StepMin != nil {
				grid[len(grid)-1].cells[i] = "variable"
				notes = append(notes, fmt.Sprintf("%s step: %v..%v %s", printable(r.Dataset), r.StepMin, r.StepMax, printable(r.Units)))
			}
		}
	}
	if err := t.renderGrid(a, false); err != nil {
		return err
	}
	for _, note := range notes {
		if _, err := fmt.Fprintln(a.out, strings.TrimSpace(note)); err != nil {
			return err
		}
	}
	return nil
}
