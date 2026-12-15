package inspect

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

type ExtractOptions struct {
	Generalize, Defaults, Storage bool
	Dimensions                    []string
}

func (f *File) ExtractSchema(opts ExtractOptions) (Map, error) {
	nodes := map[string]Map{}
	root := Map{}
	names := Map{}
	bind := map[string]string{}
	for _, spec := range opts.Dimensions {
		name, axes, ok := strings.Cut(spec, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("expected NAME=/path:axis,...")
		}
		names[name] = Map{}
		for axis := range strings.SplitSeq(axes, ",") {
			if _, ok := bind[axis]; ok {
				return nil, fmt.Errorf("duplicate axis %s", axis)
			}
			bind[axis] = name
		}
	}
	serial := 0
	leaf := func(p string, t format.Datatype, s format.Dataspace, ds *format.Dataset) (Map, error) {
		m := Map{"dtype": Type(t), "shape": nil}
		if s.Null {
			return m, nil
		}
		shape := []any{}
		var unlimited []string
		for i, n := range s.Shape {
			key := p + ":" + strconv.Itoa(i)
			name := bind[key]
			delete(bind, key)
			growing := opts.Storage && ds != nil && i < len(s.Max) && s.Max[i] == format.Undefined
			if growing && name == "" {
				for {
					serial++
					name = fmt.Sprintf("D%d", serial)
					if names[name] == nil {
						break
					}
				}
				names[name] = Map{}
				if !opts.Generalize {
					names[name] = Map{"const": n}
				}
			}
			if growing {
				unlimited = append(unlimited, name)
			}
			switch {
			case name != "":
				shape = append(shape, name)
			case opts.Generalize:
				shape = append(shape, "*")
			default:
				shape = append(shape, n)
			}
		}
		m["shape"] = shape
		if opts.Defaults && len(shape) == 0 && slices.Contains([]string{"int", "uint", "float", "string"}, t.Class) {
			x, err := f.PreviewValue(p, t, s, 1)
			if err != nil {
				return nil, err
			}
			m["default"] = x
		}
		if opts.Storage && ds != nil {
			st := Storage(ds)
			delete(st, "layout")
			if len(unlimited) > 0 {
				st["unlimited"] = unlimited
			}
			for k := range st {
				if strings.HasPrefix(k, "filter_") {
					return nil, fmt.Errorf("unrepresentable %s", k)
				}
			}
			if b := f.ExplicitFill(ds); len(b) > 0 {
				switch {
				case t.Variable:
					st["fill"] = ""
				case t.Class == "vlen":
					st["fill"] = []any{}
				case t.Class == "int" || t.Class == "uint" || t.Class == "float" || t.Class == "string":
					if uint64(len(b)) != t.Size {
						return nil, format.ErrInvalid
					}
					x, err := Decode(&format.Values{Type: t, Raw: b}, nil)
					if err != nil {
						return nil, err
					}
					st["fill"] = x
				default:
					return nil, fmt.Errorf("unrepresentable %s fill", t.Class)
				}
			}
			if len(st) > 0 {
				m["storage"] = st
			}
		}
		return m, nil
	}
	err := f.Walk("/", -1, func(p string, o *format.Object, link string, _ int) error {
		if o == nil {
			return fmt.Errorf("%s: cannot express link %s in schema", p, link)
		}
		m := Map{"kind": "group"}
		switch {
		case o.Dataset != nil:
			ds := o.Dataset
			v, err := leaf(p, ds.Type, ds.Space, ds)
			if err != nil {
				return err
			}
			m = v
			m["kind"] = "dataset"
		case o.Datatype != nil:
			dt := *o.Datatype
			dt.Committed = ""
			m = Map{"kind": "datatype", "dtype": Type(dt)}
		default:
			if len(o.Links) > 0 {
				m["required"] = Keys(o.Links)
				m["properties"] = Map{}
			}
		}
		if len(o.Attributes) > 0 {
			props := Map{}
			for k, v := range o.Attributes {
				spec, err := leaf(Join(p, "@"+k), v.Type, v.Space, nil)
				if err != nil {
					return err
				}
				props[k] = spec
			}
			m["attributes"] = Map{"required": Keys(props), "properties": props}
		}
		if p == "/" {
			root = m
		} else {
			nodes[path.Dir(p)]["properties"].(Map)[path.Base(p)] = m
		}
		nodes[p] = m
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(bind) > 0 {
		return nil, fmt.Errorf("unknown axis %s", Keys(bind)[0])
	}
	if len(names) > 0 {
		root["dimensions"] = names
	}
	return root, nil
}
