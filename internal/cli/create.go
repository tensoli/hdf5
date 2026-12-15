package cli

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
	"github.com/tensoli/hdf5/internal/inspect"
	"github.com/tensoli/hdf5/internal/schema"
	"go.yaml.in/yaml/v3"
)

type createFlags struct {
	inputs                              string
	dims, groups, shapes, values, files []string
	force, dry, tree                    bool
}
type inputDoc struct {
	Dimensions object
	Shapes     map[string][]uint64
	Values     object
	Groups     []string
	Files      object
}

func assignments(list []string, apply func(string, string) error) error {
	for _, arg := range list {
		k, v, ok := strings.Cut(arg, "=")
		if !ok || k == "" {
			return fmt.Errorf("expected NAME=VALUE: %q", arg)
		}
		if err := apply(k, v); err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
	}
	return nil
}

func (c createFlags) request(files *[]*os.File) (schema.Request, error) {
	var doc inputDoc
	r := schema.Request{Dimensions: map[string]uint64{}, Scoped: map[string]map[string]uint64{}, Rows: map[string]format.RowSource{}, Sizes: map[string]uint64{}}
	if c.inputs != "" {
		if err := load(c.inputs, &doc); err != nil {
			return r, err
		}
	}
	if doc.Dimensions == nil {
		doc.Dimensions = object{}
	}
	if doc.Values == nil {
		doc.Values = object{}
	}
	if doc.Files == nil {
		doc.Files = object{}
	}
	if doc.Shapes == nil {
		doc.Shapes = map[string][]uint64{}
	}
	if err := assignments(c.dims, func(k, v string) error { doc.Dimensions[k] = v; return nil }); err != nil {
		return r, err
	}
	for k, x := range doc.Dimensions {
		if sub, ok := x.(object); ok {
			r.Scoped[k] = map[string]uint64{}
			for name, y := range sub {
				n, err := strconv.ParseUint(fmt.Sprint(y), 10, 64)
				if err != nil {
					return r, err
				}
				r.Scoped[k][name] = n
			}
		} else {
			n, err := strconv.ParseUint(fmt.Sprint(x), 10, 64)
			if err != nil {
				return r, err
			}
			r.Dimensions[k] = n
		}
	}
	if err := assignments(c.shapes, func(k, v string) error {
		var shape []uint64
		for x := range strings.SplitSeq(v, ",") {
			n, err := strconv.ParseUint(x, 10, 64)
			if err != nil {
				return err
			}
			shape = append(shape, n)
		}
		doc.Shapes[k] = shape
		return nil
	}); err != nil {
		return r, err
	}
	if err := assignments(c.values, func(k, v string) error {
		var x any = ""
		if v != "" {
			if err := yaml.Unmarshal([]byte(v), &x); err != nil {
				return err
			}
		}
		doc.Values[k] = x
		delete(doc.Files, k)
		return nil
	}); err != nil {
		return r, err
	}
	if err := assignments(c.files, func(k, v string) error {
		p, err := filepath.Abs(v)
		if err != nil {
			return err
		}
		doc.Files[k] = p
		delete(doc.Values, k)
		return nil
	}); err != nil {
		return r, err
	}
	for k, x := range doc.Files {
		name, ok := x.(string)
		var row format.RowSource
		if !ok {
			m, ok := x.(object)
			if !ok {
				return r, fmt.Errorf("%s: expected file path or mapping", k)
			}
			name, _ = m["path"].(string)
			for field, v := range m {
				switch field {
				case "path":
				case "offset", "stride":
					n, err := strconv.ParseUint(fmt.Sprint(v), 10, 64)
					if err != nil {
						return r, err
					}
					if field == "offset" {
						row.Offset = n
					} else {
						row.Stride = n
					}
				case "shape":
					axes, ok := v.([]any)
					if !ok {
						return r, fmt.Errorf("%s: expected file shape", k)
					}
					var shape []uint64
					for _, x := range axes {
						n, err := strconv.ParseUint(fmt.Sprint(x), 10, 64)
						if err != nil {
							return r, err
						}
						shape = append(shape, n)
					}
					if _, specified := doc.Shapes[k]; !specified {
						doc.Shapes[k] = shape
					}
				default:
					return r, fmt.Errorf("%s: unknown file setting %q", k, field)
				}
			}
		}
		if name == "" {
			return r, fmt.Errorf("%s: missing file path", k)
		}
		if !filepath.IsAbs(name) {
			name = filepath.Join(filepath.Dir(c.inputs), name)
		}
		f, err := os.Open(name)
		if err != nil {
			return r, err
		}
		*files = append(*files, f)
		st, err := f.Stat()
		if err != nil {
			return r, err
		}
		if !st.Mode().IsRegular() {
			return r, fmt.Errorf("%s: expected regular file", name)
		}
		row.Reader = f
		r.Rows[k] = row
		r.Sizes[k] = uint64(st.Size())
	}
	r.Groups = append(doc.Groups, c.groups...)
	r.Values = doc.Values
	r.Shapes = doc.Shapes
	return r, nil
}

func (a *app) create(args []string, c createFlags) error {
	if c.tree && !c.dry {
		return fmt.Errorf("--tree requires --dry-run")
	}
	if args[0] == "-" && c.inputs == "-" {
		return fmt.Errorf("stdin can supply only one document")
	}
	s, err := loadSchema(args[0])
	if err != nil {
		return err
	}
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	r, err := c.request(&files)
	if err != nil {
		return err
	}
	plan, err := s.Resolve(r)
	if err != nil {
		return err
	}
	if !plan.Ready {
		return fmt.Errorf("missing creation inputs: %s", strings.Join(plan.Missing, ", "))
	}
	dest := args[1]
	if c.dry {
		return a.previewPlan(dest, plan, c.tree)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".hdf5-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = s.WritePlan(tmp, plan.Root)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if c.force {
		err = os.Rename(tmp.Name(), dest)
	} else {
		err = os.Link(tmp.Name(), dest)
	}
	if err != nil {
		return err
	}
	return a.emit(object{"output": dest, "valid": true})
}

func (a *app) previewPlan(dest string, plan *schema.Resolution, tree bool) error {
	root := &line{name: "/"}
	datasets := object{}
	var total uint64
	var walk func(string, *line, *format.Node) error
	walk = func(p string, l *line, n *format.Node) error {
		if v := n.Data; v != nil {
			space := format.Dataspace{Shape: v.Shape, Null: n.Null}
			l.value = inspect.Label(v.Type) + inspect.Shape(space)
			size, err := format.ByteSize(v.Type.Size, v.Shape, math.MaxInt)
			if err != nil {
				return err
			}
			if n.Null {
				size = 0
			}
			if uint64(size) > math.MaxUint64-total {
				return format.ErrLimit
			}
			total += uint64(size)
			datasets[p] = object{"dtype": inspect.Type(v.Type), "shape": inspect.Space(space), "logical_bytes": size}
		} else if p != "/" {
			l.name += "/"
		}
		for _, k := range inspect.Keys(n.Attrs) {
			l.add("@"+k, inspect.Label(n.Attrs[k].Type))
		}
		for _, k := range inspect.Keys(n.Children) {
			if err := walk(inspect.Join(p, k), l.add(k, ""), n.Children[k]); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("/", root, plan.Root); err != nil {
		return err
	}
	if tree {
		return a.render(root)
	}
	return a.emit(object{"output": dest, "ready": true, "dimensions": plan.Dimensions, "datasets": datasets, "logical_bytes": total})
}
