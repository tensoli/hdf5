package schema

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

// Request supplies logical inputs without changing the low-level Inputs API.
type Request struct {
	Dimensions map[string]uint64
	Scoped     map[string]map[string]uint64
	Shapes     map[string][]uint64
	Groups     []string
	Values     map[string]any
	Rows       map[string]format.RowSource
	Sizes      map[string]uint64
}

type Resolution struct {
	Root       *format.Node                 `json:"-" yaml:"-"`
	Dimensions map[string]map[string]uint64 `json:"dimensions,omitempty" yaml:"dimensions,omitempty"`
	Missing    []string                     `json:"missing,omitempty" yaml:"missing,omitempty"`
	Ready      bool                         `json:"ready" yaml:"ready"`
}

type mapping = map[string]any

func mappingOf(x any) mapping                   { m, _ := x.(mapping); return m }
func sortedKeys[T any](m map[string]T) []string { return slices.Sorted(maps.Keys(m)) }

// Expand only requested paths and required descendants. Each occurrence of a
// pattern gets its own copy, since wildcard extents are independent.
func (r Request) expand(doc mapping) (mapping, map[string]mapping, error) {
	requested := map[string]map[string]bool{}
	groups := map[string]bool{}
	add := func(p string) error {
		parts, err := names(p)
		if err != nil {
			return fmt.Errorf("%q: %w", p, err)
		}
		parent := "/"
		for i, part := range parts {
			if strings.HasPrefix(part, "@") && i+1 < len(parts) {
				return fmt.Errorf("%s: attribute must be last", p)
			}
			if requested[parent] == nil {
				requested[parent] = map[string]bool{}
			}
			requested[parent][part] = true
			parent = path.Join(parent, part)
		}
		return nil
	}
	for _, p := range append(slices.Clone(r.Groups), sortedKeys(r.Scoped)...) {
		groups[p] = true
		if err := add(p); err != nil {
			return nil, nil, err
		}
	}
	for _, list := range [][]string{sortedKeys(r.Shapes), sortedKeys(r.Values), sortedKeys(r.Rows)} {
		for _, p := range list {
			if err := add(p); err != nil {
				return nil, nil, err
			}
		}
	}
	nodes := map[string]mapping{}
	var visit func(string, mapping) (mapping, error)
	visit = func(p string, src mapping) (mapping, error) {
		if len(nodes) >= 100000 || strings.Count(p, "/") > 128 {
			return nil, format.ErrLimit
		}
		dst := maps.Clone(src)
		if dst == nil {
			dst = mapping{}
		}
		nodes[p] = dst
		group := p == "/" || src["kind"] == "group" || src["dtype"] == nil && (src["properties"] != nil || src["patternProperties"] != nil)
		if groups[p] && !group {
			return nil, fmt.Errorf("%s: expected group", p)
		}
		if _, ok := r.Shapes[p]; ok && group {
			return nil, fmt.Errorf("%s: cannot shape a group", p)
		}
		for _, attr := range []bool{false, true} {
			container := src
			if attr {
				container = mappingOf(src["attributes"])
			}
			props := mappingOf(container["properties"])
			wanted := map[string]bool{}
			required, _ := container["required"].([]any)
			for _, n := range required {
				wanted[n.(string)] = true
			}
			for k := range requested[p] {
				if strings.HasPrefix(k, "@") == attr {
					wanted[strings.TrimPrefix(k, "@")] = true
				}
			}
			if len(wanted) == 0 {
				continue
			}
			if !attr && !group {
				return nil, fmt.Errorf("%s: expected group", p)
			}
			out := mapping{}
			req := []any{}
			for _, name := range sortedKeys(wanted) {
				key := name
				if attr {
					key = "@" + key
				}
				child := path.Join(p, key)
				if name == "" || strings.Contains(name, "/") || name == "." || name == ".." {
					return nil, fmt.Errorf("invalid name %q", name)
				}
				spec := mappingOf(props[name])
				if spec == nil {
					for pattern, rule := range mappingOf(container["patternProperties"]) {
						ok, err := regexp.MatchString(pattern, name)
						if err != nil {
							return nil, err
						}
						// Boolean schemas constrain validation but supply no
						// creation definition, regardless of iteration order.
						if candidate := mappingOf(rule); ok && candidate != nil {
							if spec != nil {
								return nil, fmt.Errorf("%s: ambiguous creation patterns", child)
							}
							spec = candidate
						}
					}
				}
				if spec == nil {
					return nil, fmt.Errorf("%s: no concrete definition", child)
				}
				v, err := visit(child, spec)
				if err != nil {
					return nil, err
				}
				out[name] = v
				req = append(req, name)
			}
			if attr {
				dst["attributes"] = mapping{"required": req, "properties": out}
			} else {
				dst["properties"] = out
				dst["required"] = req
			}
		}
		return dst, nil
	}
	root, err := visit("/", doc)
	return root, nodes, err
}

// Resolve builds the same concrete tree for dry runs and actual writes.
func (s *Schema) Resolve(r Request) (*Resolution, error) {
	root, nodes, err := r.expand(s.document)
	if err != nil {
		return nil, err
	}
	out := &Resolution{Dimensions: map[string]map[string]uint64{}}
	p := planner{Inputs: Inputs{Rows: r.Rows, Values: map[string]*format.Values{}}, root: root, local: map[string]map[string]uint64{}}
	bound := bindings{}
	used := map[symbol]bool{}
	scope := func(key, name string) symbol {
		for d := path.Dir(key); ; d = path.Dir(d) {
			if mappingOf(nodes[d]["dimensions"])[name] != nil {
				return symbol{d, name}
			}
			if d == "/" {
				break
			}
		}
		return symbol{path.Dir(key), name}
	}
	for _, key := range sortedKeys(nodes) {
		spec := nodes[key]
		if spec["kind"] == "datatype" || spec["dtype"] == nil {
			if _, ok := r.Values[key]; ok {
				return nil, fmt.Errorf("%s: values require a dataset or attribute with a concrete datatype", key)
			}
			continue
		}
		t, err := parseType(spec["dtype"])
		if err != nil {
			return nil, err
		}
		var dt format.Datatype
		if t.committed != "" {
			dt, err = p.namedType(t.committed)
		} else {
			dt, err = concrete(t)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		axes, err := parseShape(spec["shape"])
		if err != nil {
			return nil, err
		}
		shape, explicit := r.Shapes[key]
		value, provided := r.Values[key]
		rows, fromFile := r.Rows[key]
		if provided && fromFile {
			return nil, fmt.Errorf("%s: cannot specify both file and value", key)
		}
		if !provided && !fromFile && len(axes) == 0 && spec["const"] != nil {
			spec["default"] = spec["const"]
		}
		if provided {
			v, err := encodeInput(dt, value, len(axes))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			if explicit && !slices.Equal(shape, v.Shape) {
				return nil, fmt.Errorf("%s: supplied shape differs from values", key)
			}
			shape = v.Shape
			explicit = true
			p.Values[key] = v
		} else if fromFile && !explicit && len(axes) == 1 && rows.Stride == 0 {
			size := r.Sizes[key]
			if rows.Offset > size || (size-rows.Offset)%dt.Size != 0 {
				return nil, fmt.Errorf("%s: incomplete element", key)
			}
			shape = []uint64{(size - rows.Offset) / dt.Size}
			explicit = true
		} else if strings.HasPrefix(path.Base(key), "@") && spec["default"] == nil && !fromFile {
			out.Missing = append(out.Missing, key)
		}
		if !explicit {
			continue
		}
		if len(shape) != len(axes) || axes == nil {
			return nil, fmt.Errorf("%s: expected rank %d, got %v", key, len(axes), shape)
		}
		raw := slices.Clone(spec["shape"].([]any))
		spec["shape"] = raw
		for i, a := range axes {
			n := shape[i]
			switch a.name {
			case "*":
				raw[i] = json.Number(fmt.Sprint(n))
			case "":
				if n != a.size {
					return nil, fmt.Errorf("%s: axis %d requires %d, got %d", key, i, a.size, n)
				}
			default:
				k := scope(key, a.name)
				size := n - uint64(a.offset)
				if a.offset > 0 && size > n || a.offset < 0 && size < n {
					return nil, fmt.Errorf("%s: invalid extent %d", key, n)
				}
				if prev, ok := bound[k]; ok && prev.size != size {
					return nil, fmt.Errorf("%s: %s=%d conflicts with %d from %s", key, k.name, size, prev.size, prev.path)
				}
				bound[k] = binding{size, key}
			}
		}
	}
	for _, key := range sortedKeys(nodes) {
		spec := nodes[key]
		axes, err := parseShape(spec["shape"])
		if err != nil {
			return nil, err
		}
		st, err := parseStorage(spec)
		if err != nil {
			return nil, err
		}
		dims := map[string]uint64{}
		p.local[key] = dims
		for _, a := range append(axes, st.chunks...) {
			if a.name == "" {
				continue
			}
			if a.name == "*" {
				out.Missing = append(out.Missing, key+" shape")
				continue
			}
			k := scope(key, a.name)
			n, ok := r.Scoped[k.path][k.name]
			if ok {
				used[k] = true
			} else {
				n, ok = r.Dimensions[k.name]
				if ok {
					used[symbol{"", k.name}] = true
				}
			}
			if b, found := bound[k]; found {
				if ok && n != b.size {
					return nil, fmt.Errorf("%s: %s=%d conflicts with %d from %s", key, k.name, n, b.size, b.path)
				}
				n, ok = b.size, true
			}
			if !ok {
				if c := mappingOf(mappingOf(nodes[k.path]["dimensions"])[k.name])["const"]; c != nil {
					n, err = unsignedNumber(c)
					if err != nil {
						return nil, err
					}
					ok = true
				}
			}
			if !ok {
				out.Missing = append(out.Missing, k.path+":"+k.name)
				continue
			}
			dims[k.name] = n
			if out.Dimensions[k.path] == nil {
				out.Dimensions[k.path] = map[string]uint64{}
			}
			out.Dimensions[k.path][k.name] = n
		}
	}
	for name := range r.Dimensions {
		if !used[symbol{"", name}] {
			return nil, fmt.Errorf("unused dimension %s", name)
		}
	}
	for group, dims := range r.Scoped {
		for name := range dims {
			if !used[symbol{group, name}] {
				return nil, fmt.Errorf("unused dimension %s:%s", group, name)
			}
		}
	}
	if len(out.Missing) > 0 {
		slices.Sort(out.Missing)
		out.Missing = slices.Compact(out.Missing)
		return out, nil
	}
	out.Root, err = s.plan(p)
	if err != nil {
		return nil, err
	}
	if err := checkSources("/", out.Root, r.Sizes); err != nil {
		return nil, err
	}
	if s.schema != nil && !s.hasScales && projectable(out.Root) {
		o, err := plannedObject(out.Root, 0)
		if err != nil {
			return nil, err
		}
		o.project()
		if err = s.validateObject(o); err != nil {
			return nil, err
		}
	}
	out.Ready = true
	return out, nil
}

func projectable(n *format.Node) bool {
	if n.Datatype != nil || n.Data != nil && format.HasReferences(n.Data.Type) {
		return false
	}
	for _, v := range n.Attrs {
		if format.HasReferences(v.Type) {
			return false
		}
	}
	for _, c := range n.Children {
		if !projectable(c) {
			return false
		}
	}
	return true
}

func checkSources(p string, n *format.Node, sizes map[string]uint64) error {
	if len(n.Chunks) != 0 {
		if err := format.CheckChunks(n); err != nil {
			return fmt.Errorf("%s: invalid chunk layout: %w", p, err)
		}
	}
	if r := n.Rows; r != nil {
		w, err := format.ByteSize(n.Data.Type.Size, n.Data.Shape[1:], 64<<20)
		if err != nil {
			return err
		}
		width, count, size := uint64(w), n.Data.Shape[0], sizes[p]
		step := r.Stride
		if step == 0 {
			step = width
		}
		if step < width || width == 0 || r.Offset > size || count > 0 && (size-r.Offset < width || count-1 > (size-r.Offset-width)/step) {
			return fmt.Errorf("%s: insufficient source bytes or invalid stride", p)
		}
	}
	for k, c := range n.Children {
		if err := checkSources(path.Join(p, k), c, sizes); err != nil {
			return err
		}
	}
	return nil
}
