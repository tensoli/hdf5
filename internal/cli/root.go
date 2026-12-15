// Package cli provides the standalone hdf5 command.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	json, color                                  bool
	depth                                        int
	limit                                        uint64
	attrs, fields, storage, recursive, attrsOnly bool
	slice, field, format                         string
}

var mismatch = errors.New("comparison failed")

func Run(args []string, out, stderr io.Writer) int {
	a := &app{out: out}
	if f, ok := out.(*os.File); ok {
		st, err := f.Stat()
		a.color = err == nil && st.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == ""
	}
	root := &cobra.Command{Use: "hdf5", Short: "Inspect, validate and create HDF5 files", SilenceUsage: true, SilenceErrors: true}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetArgs(args)
	root.SetOut(out)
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
			f, err := inspect.Open(args[0])
			if err != nil {
				return err
			}
			defer f.Close()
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
	r := add("read FILE PATH", "Read a dataset or /path/@attribute", 2, 2, a.read)
	r.Flags().StringVar(&a.slice, "slice", "", "zero-based start:stop:step per axis, separated by commas")
	r.Flags().StringVar(&a.field, "field", "", "comma-separated compound fields")
	r.Flags().StringVar(&a.format, "format", "", "yaml, json or csv")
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

func (a *app) emit(v any) error {
	if a.json || a.format == "json" {
		e := json.NewEncoder(a.out)
		e.SetIndent("", "  ")
		return e.Encode(v)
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
	e := yaml.NewEncoder(a.out)
	e.SetIndent(2)
	if err := e.Encode(&node); err != nil {
		return err
	}
	return e.Close()
}
