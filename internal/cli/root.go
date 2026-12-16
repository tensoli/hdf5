// Package cli provides the standalone hdf5 command.
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/tensoli/hdf5/internal/inspect"
	"github.com/tensoli/hdf5/internal/schema"
)

type app struct {
	out                                          io.Writer
	current                                      *inspect.File
	json, color                                  bool
	depth                                        int
	limit                                        uint64
	attrs, fields, storage, recursive, attrsOnly bool
	slice, field, format                         string
}

var mismatch = errors.New("comparison failed")

// Shell commands borrow the session snapshot. Standalone commands own it.
func (a *app) open(name string) (*inspect.File, error) {
	if a.current != nil {
		return a.current, nil
	}
	return inspect.Open(name)
}

func (a *app) release(f *inspect.File) {
	if f != a.current {
		f.Close()
	}
}

func newApp(out io.Writer) *app {
	a := &app{out: out}
	if f, ok := out.(*os.File); ok {
		st, err := f.Stat()
		a.color = err == nil && st.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
	}
	return a
}

func (a *app) commands(stderr io.Writer) *cobra.Command {
	root := &cobra.Command{Use: "hdf5", Short: "Inspect, validate and create HDF5 files", SilenceUsage: true, SilenceErrors: true}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetOut(a.out)
	root.SetErr(stderr)
	root.PersistentFlags().BoolVar(&a.json, "json", false, "emit JSON instead of YAML")
	add := func(use, short string, n, m int, run func([]string) error) *cobra.Command {
		c := &cobra.Command{Use: use, Short: short, Args: cobra.RangeArgs(n, m), RunE: func(_ *cobra.Command, args []string) error { return run(args) }}
		root.AddCommand(c)
		return c
	}
	view := func(use, short string) *cobra.Command {
		kind := strings.Fields(use)[0]
		return add(use, short, 1, 2, func(args []string) error {
			f, err := a.open(args[0])
			if err != nil {
				return err
			}
			defer a.release(f)
			p := "/"
			if len(args) > 1 {
				p = args[1]
			}
			if !strings.HasPrefix(p, "/") {
				return fmt.Errorf("expected absolute HDF5 path: %q", p)
			}
			return a.view(f, kind, p)
		})
	}
	d := view("dump FILE [PATH]", "Summarize contents as YAML")
	t := view("tree FILE [PATH]", "List groups, datasets and links")
	for _, c := range []*cobra.Command{t, d} {
		c.Flags().IntVar(&a.depth, "depth", -1, "maximum child depth (-1 for all)")
	}
	d.Flags().Uint64Var(&a.limit, "limit", 10, "maximum inline elements per array")
	d.Flags().BoolVar(&a.attrsOnly, "attributes-only", false, "skip dataset values")
	t.Flags().BoolVar(&a.attrs, "attributes", false, "include attribute values")
	t.Flags().BoolVar(&a.fields, "fields", false, "expand compound fields")
	t.Flags().BoolVar(&a.storage, "storage", false, "show layouts, chunks and filters")
	i := view("info FILE [PATH]", "Inspect file and object metadata")
	i.Flags().BoolVar(&a.recursive, "recursive", false, "include descendants")
	add("axes FILE PATH", "Show dataset dimensions, attached coordinates and spacing", 2, 2, a.axes)
	r := add("read FILE PATH", "Read a dataset or /path/@attribute", 2, 2, a.read)
	r.Flags().StringVar(&a.slice, "slice", "", "zero-based start:stop:step per axis, separated by commas")
	r.Flags().StringVar(&a.field, "field", "", "comma-separated compound fields")
	r.Flags().StringVar(&a.format, "format", "", "yaml, json or csv")
	var table tableOptions
	tc := add("table FILE PATH", "Display records, vectors or a matrix as a table", 2, 2, func(args []string) error { return a.table(args, table) })
	tf := tc.Flags()
	tf.StringVar(&table.field, "field", "", "comma-separated record fields or group members in display order")
	tf.StringVar(&table.slice, "slice", "", "zero-based start:stop:step per axis, separated by commas")
	tf.IntVar(&table.limit, "limit", 0, "maximum displayed rows (default: fit terminal)")
	tf.BoolVar(&table.all, "all", false, "show all selected rows and columns")
	tf.BoolVar(&table.types, "types", false, "show column datatypes")
	tf.IntVar(&table.width, "width", 0, "terminal width in columns (default: auto)")
	tf.StringVar(&table.color, "color", "auto", "auto, always or never")
	tf.BoolVar(&table.ascii, "ascii", false, "use plain ASCII without color")
	tc.MarkFlagsMutuallyExclusive("all", "limit")
	var plot plotOptions
	pc := add("plot FILE PATH", "Plot a numeric series or heatmap in the terminal", 2, 2, func(args []string) error { return a.plot(args, plot) })
	pf := pc.Flags()
	pf.StringVar(&plot.slice, "slice", "", "zero-based start:stop:step per axis, separated by commas")
	pf.IntVar(&plot.width, "width", 0, "plot columns (default: fit terminal)")
	pf.IntVar(&plot.height, "height", 0, "plot rows (default: fit terminal)")
	pf.StringVar(&plot.scale, "scale", "", "linear, log or sqrt")
	pf.StringVar(&plot.reduce, "reduce", "max", "max, mean or min per display bin")
	pf.StringVar(&plot.color, "color", "auto", "auto, always or never")
	pf.BoolVar(&plot.ascii, "ascii", false, "use plain ASCII without color")
	pf.StringVar(&plot.x, "x", "", "horizontal coordinate dataset")
	pf.StringVar(&plot.y, "y", "", "vertical coordinate dataset for heatmaps")
	var opts inspect.ExtractOptions
	s := add("schema FILE", "Extract a reusable schema", 1, 1, func(args []string) error { return a.extract(args[0], opts) })
	s.Flags().BoolVar(&opts.Storage, "storage", false, "include supported creation settings")
	s.Flags().BoolVar(&opts.Defaults, "defaults", false, "include scalar defaults")
	s.Flags().BoolVar(&opts.Generalize, "generalize", false, "replace independent extents with wildcards")
	s.Flags().StringArrayVar(&opts.Dimensions, "dimension", nil, "bind NAME=/path:axis,/other:axis")
	add("validate FILE SCHEMA", "Validate a file against a schema", 2, 2, a.validate)
	var creation bool
	check := add("check SCHEMA", "Compile a YAML or JSON schema", 1, 1, func(args []string) error {
		s, err := loadSchema(args[0])
		if err != nil || !creation {
			return a.verdict(err)
		}
		plan, err := s.Resolve(schema.Request{})
		if err != nil {
			return a.emit(object{"valid": true, "creation": object{"ready": false, "error": err.Error()}})
		}
		return a.emit(object{"valid": true, "creation": plan})
	})
	check.Flags().BoolVar(&creation, "creation", false, "show missing creation inputs")
	var c createFlags
	create := add("create SCHEMA OUTPUT", "Create an HDF5 file from a schema", 2, 2, func(args []string) error { return a.create(args, c) })
	flags := create.Flags()
	flags.StringVar(&c.inputs, "inputs", "", "YAML initialization document")
	flags.StringArrayVar(&c.dims, "dim", nil, "NAME=SIZE")
	flags.StringArrayVar(&c.groups, "group", nil, "optional group path")
	flags.StringArrayVar(&c.shapes, "shape", nil, "/path=ROWS,COLUMNS")
	flags.StringArrayVar(&c.values, "set", nil, "/path=YAML value")
	flags.StringArrayVar(&c.files, "file", nil, "/path=FILE containing packed rows")
	flags.BoolVar(&c.force, "force", false, "replace an existing destination")
	flags.BoolVar(&c.dry, "dry-run", false, "show the resolved plan without writing")
	flags.BoolVar(&c.tree, "tree", false, "display dry run as a tree")
	add("verify FILE", "Read all local datasets and attributes, checking stored checksums", 1, 1, func(args []string) error {
		f, err := a.open(args[0])
		if err != nil {
			return err
		}
		defer a.release(f)
		result, err := f.Verify()
		if err != nil {
			return a.verdict(err)
		}
		return a.emit(result)
	})
	add("stats FILE PATH", "Compute numeric statistics in bounded selections", 2, 2, func(args []string) error {
		f, err := a.open(args[0])
		if err != nil {
			return err
		}
		defer a.release(f)
		result, err := f.Stats(args[1])
		if err != nil {
			return err
		}
		return a.emit(result)
	})
	var comparison inspect.DiffOptions
	diff := add("diff BEFORE AFTER", "Compare HDF5 files", 2, 2, func(args []string) error {
		first, err := a.open(args[0])
		if err != nil {
			return err
		}
		defer a.release(first)
		second, err := inspect.Open(args[1])
		if err != nil {
			return err
		}
		defer second.Close()
		result, equal, err := first.Diff(second, comparison)
		if err != nil {
			return err
		}
		if err := a.emit(result); err != nil {
			return err
		}
		if !equal {
			return mismatch
		}
		return nil
	})
	diff.Flags().BoolVar(&comparison.Storage, "storage", false, "include layouts and filters")
	diff.Flags().BoolVar(&comparison.Values, "values", false, "compare dataset contents")
	diff.Flags().BoolVar(&comparison.IgnoreDimensions, "ignore-dimensions", false, "ignore dataset extents")
	add("version", "Print build information", 0, 0, func([]string) error {
		data := map[string]any{"version": "devel"}
		if b, ok := debug.ReadBuildInfo(); ok {
			data["go"] = b.GoVersion
			data["version"] = b.Main.Version
			for _, s := range b.Settings {
				if s.Key == "vcs.revision" {
					data["revision"] = s.Value
				}
			}
		}
		return a.emit(data)
	})
	return root
}

func Run(args []string, out, stderr io.Writer) int {
	a := newApp(out)
	root := a.commands(stderr)
	root.AddCommand(a.shellCommand())
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return 0
	}
	if errors.Is(err, mismatch) {
		return 1
	}
	fmt.Fprintln(stderr, "hdf5:", err)
	return 2
}

// JSON has no non-finite number literals. Normalize only the CLI's
// decoded output tree, leaving finite numbers at their original widths.
func jsonValue(v any) any {
	switch x := v.(type) {
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return jsonValue(float64(x))
		}
	case float64:
		switch {
		case math.IsNaN(x):
			return "NaN"
		case math.IsInf(x, 1):
			return "Infinity"
		case math.IsInf(x, -1):
			return "-Infinity"
		}
	case []any:
		for i := range x {
			x[i] = jsonValue(x[i])
		}
	case object:
		for k := range x {
			x[k] = jsonValue(x[k])
		}
	}
	return v
}

func (a *app) emit(v any) error {
	if a.json || a.format == "json" {
		e := json.NewEncoder(a.out)
		e.SetIndent("", "  ")
		return e.Encode(jsonValue(v))
	}
	var node yaml.Node
	if err := node.Encode(v); err != nil {
		return err
	}
	var style func(*yaml.Node)
	style = func(n *yaml.Node) {
		if n.Kind == yaml.SequenceNode && len(n.Content) <= 16 {
			n.Style = yaml.FlowStyle
			for _, c := range n.Content {
				if c.Kind != yaml.ScalarNode {
					n.Style = 0
					break
				}
			}
		}
		for _, c := range n.Content {
			style(c)
		}
	}
	style(&node)
	var buf bytes.Buffer
	out := a.out
	if a.color {
		out = &buf
	}
	e := yaml.NewEncoder(out)
	e.SetIndent(2)
	if err := e.Encode(&node); err != nil {
		return err
	}
	if err := e.Close(); err != nil {
		return err
	}
	if a.color {
		for text := range strings.SplitAfterSeq(buf.String(), "\n") {
			if k, v, ok := strings.Cut(text, ": "); ok {
				text = "\033[36m" + k + "\033[0m: \033[38;5;147m" + strings.TrimSuffix(v, "\n") + "\033[0m\n"
			}
			if _, err := io.WriteString(a.out, text); err != nil {
				return err
			}
		}
	}
	return nil
}
