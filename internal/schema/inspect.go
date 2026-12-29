package schema

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

// A hard link may appear under multiple independently scoped dimension
// declarations. Detect cycles on the active path, not across sibling paths.
type projection struct {
	src       format.Source
	meta      *format.Metadata
	active    map[*format.Object]bool
	remaining int
	scalars   map[*format.Dataset]any
}

func inspect(src format.Source, scales bool) (*object, error) {
	meta, err := format.Inspect(src, 64<<20)
	if err != nil {
		return nil, err
	}
	p := projection{src: src, meta: meta, active: make(map[*format.Object]bool), remaining: 1_000_000, scalars: make(map[*format.Dataset]any)}
	root, err := p.visit("/", meta.Objects[meta.Root])
	if err == nil {
		for _, o := range meta.Objects {
			if o.Datatype != nil {
				root.lookup = meta.Lookup
				break
			}
		}
	}
	if err == nil && scales {
		budget := uint64(64 << 20)
		root.checkScales = func(path string, want *format.DimensionScales) error {
			got, err := meta.DimensionScales(src, path, &budget)
			if err != nil {
				return err
			}
			return matchScales(got, want, func(actual, expected string) bool {
				a, err := meta.Lookup(expected)
				b, _ := meta.Lookup(actual)
				return err == nil && a == b
			})
		}
	}
	return root, err
}

func (p *projection) visit(path string, node *format.Object) (*object, error) {
	p.remaining -= 1 + len(node.Attributes)
	if p.remaining < 0 || len(p.active) > 128 || len(path) > 65536 {
		return nil, fmt.Errorf("%s: %w", path, format.ErrLimit)
	}
	p.active[node] = true
	defer delete(p.active, node)
	o := &object{kind: "group", attrs: make(map[string]*object, len(node.Attributes))}
	for key, a := range node.Attributes {
		attr := valueObject("attribute", a.Type, a.Space)
		if attr.scalar() {
			var err error
			if a.Type.Class == "string" {
				attr.value = a.Strings[0]
			} else {
				attr.value, err = scalar(a.Type, a.Raw)
			}
			if err != nil {
				return nil, fmt.Errorf("%s/@%s: %w", strings.TrimSuffix(path, "/"), key, err)
			}
		}
		o.attrs[key] = attr
	}
	if node.Datatype != nil {
		o.kind = "datatype"
		o.dtype = readType(*node.Datatype)
		return o, nil
	}
	if ds := node.Dataset; ds != nil {
		v := valueObject("dataset", ds.Type, ds.Space)
		v.attrs = o.attrs
		if v.scalar() {
			if cached, ok := p.scalars[ds]; ok {
				v.value = cached
				return v, nil
			}
			if v.dtype.length > 1<<20 {
				return nil, fmt.Errorf("%s: scalar string too large", path)
			}
			data, err := p.meta.Read(p.src, path, nil, 8<<20)
			if err != nil {
				return nil, err
			}
			if ds.Type.Class == "string" {
				text, e := data.Strings()
				if e != nil {
					return nil, e
				}
				if len(text[0]) > 1<<20 {
					return nil, fmt.Errorf("%s: scalar string too large", path)
				}
				v.value = text[0]
			} else {
				v.value, err = scalar(ds.Type, data.Raw)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", path, err)
				}
			}
			p.scalars[ds] = v.value
		}
		return v, nil
	}
	children := make(map[string]any)
	o.value = children
	for _, name := range slices.Sorted(maps.Keys(node.Links)) {
		next := strings.TrimSuffix(path, "/") + "/" + name
		child, err := p.meta.Lookup(next)
		if err != nil || p.active[child] {
			// External, dangling and cyclic links do not supply an object.
			p.remaining--
			if p.remaining < 0 {
				return nil, format.ErrLimit
			}
			continue
		}
		v, err := p.visit(next, child)
		if err != nil {
			return nil, err
		}
		children[name] = v
	}
	return o, nil
}

func valueObject(kind string, dt format.Datatype, space format.Dataspace) *object {
	o := &object{kind: kind, dtype: readType(dt)}
	if space.Null {
		return o
	}
	o.shape = space.Shape
	switch {
	case len(space.Shape) > 0 || dt.Class == "array" || dt.Class == "vlen":
		o.value = []any{}
	case dt.Class == "compound":
		o.value = map[string]any{}
	}
	return o
}

func (o *object) scalar() bool { return o.shape != nil && len(o.shape) == 0 && o.dtype.scalar() }

func scalar(dt format.Datatype, raw []byte) (any, error) {
	var bits uint64
	for i := range raw {
		j := i
		if !dt.BigEndian {
			j = len(raw) - 1 - i
		}
		bits = bits<<8 | uint64(raw[j])
	}
	switch dt.Class {
	case "uint":
		return json.Number(strconv.FormatUint(bits, 10)), nil
	case "int":
		shift := 64 - 8*dt.Size
		return json.Number(strconv.FormatInt(int64(bits<<shift)>>shift, 10)), nil
	case "float":
		var x float64
		switch dt.Size {
		case 2:
			exp, mant := int(bits>>10&31), bits&1023
			if exp == 31 {
				return nil, fmt.Errorf("non-finite scalar")
			}
			if exp == 0 {
				x = math.Ldexp(float64(mant), -24)
			} else {
				x = math.Ldexp(float64(mant+1024), exp-25)
			}
			if bits&0x8000 != 0 {
				x = -x
			}
		case 4:
			x = float64(math.Float32frombits(uint32(bits)))
		case 8:
			x = math.Float64frombits(bits)
		default:
			return nil, format.ErrUnsupported
		}
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, fmt.Errorf("non-finite scalar")
		}
		return x, nil
	}
	return nil, format.ErrUnsupported
}
