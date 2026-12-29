package schema

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tensoli/hdf5/internal/format"
)

type storage struct {
	chunks      []axis
	unlimited   uint32
	shuffle     bool
	fletcher32  bool
	deflate     *int
	scaleOffset *int
	fill        any
}

func parseStorage(doc map[string]any) (storage, error) {
	var st storage
	var unlimited []any
	raw, present := doc["storage"]
	if !present {
		return st, nil
	}
	m, ok := raw.(map[string]any)
	if !ok || doc["kind"] != nil && doc["kind"] != "dataset" {
		return st, errors.New("storage requires a dataset mapping")
	}
	for key, x := range m {
		switch key {
		case "chunks":
			dims, err := parseShape(x)
			if err != nil || len(dims) == 0 {
				return st, errors.New("invalid storage.chunks")
			}
			for _, a := range dims {
				if a.name == "*" || a.name == "" && a.size == 0 {
					return st, errors.New("chunk dimensions must be positive and concrete")
				}
			}
			st.chunks = dims
		case "unlimited":
			names, ok := x.([]any)
			if !ok || len(names) == 0 || len(names) > 32 {
				return st, errors.New("storage.unlimited requires 1–32 dimension names")
			}
			unlimited = names
		case "shuffle", "fletcher32":
			b, ok := x.(bool)
			if !ok {
				return st, fmt.Errorf("%s must be boolean", key)
			}
			if key == "shuffle" {
				st.shuffle = b
			} else {
				st.fletcher32 = b
			}
		case "scale_offset":
			n, err := unsignedNumber(x)
			if err != nil || n > 15 || doc["dtype"] != "float64" || m["fill"] != nil {
				return st, errors.New("scale_offset requires precision 0–15, float64 and default fill")
			}
			digits := int(n)
			st.scaleOffset = &digits
		case "deflate":
			n, err := unsignedNumber(x)
			if err != nil || n > 9 {
				return st, errors.New("deflate must be 0–9")
			}
			level := int(n)
			st.deflate = &level
		case "fill":
			if x == nil {
				return st, errors.New("fill cannot be null")
			}
			st.fill = x
		default:
			return st, fmt.Errorf("unknown storage setting %q", key)
		}
	}
	if (len(unlimited) > 0 || st.shuffle || st.fletcher32 || st.deflate != nil || st.scaleOffset != nil) && len(st.chunks) == 0 {
		return st, errors.New("storage.chunks is required")
	}
	if len(st.chunks) > 0 {
		shape, err := parseShape(doc["shape"])
		if err != nil || len(shape) != len(st.chunks) {
			return st, errors.New("chunk rank differs from shape")
		}
		for _, raw := range unlimited {
			name, ok := raw.(string)
			if !ok || !dimensionName.MatchString(name) {
				return st, errors.New("invalid unlimited dimension name")
			}
			var mask uint32
			for i, a := range shape {
				if a.name == name && a.offset == 0 {
					mask |= 1 << i
				}
			}
			if mask == 0 {
				return st, fmt.Errorf("unlimited dimension %q must appear without an offset in shape", name)
			}
			if st.unlimited&mask != 0 {
				return st, fmt.Errorf("duplicate unlimited dimension %q", name)
			}
			st.unlimited |= mask
		}
	}
	return st, nil
}

func resolve(axes []axis, dims map[string]uint64) ([]uint64, error) {
	shape := make([]uint64, len(axes))
	for i, a := range axes {
		if a.name == "" {
			shape[i] = a.size
			continue
		}
		n, ok := dims[a.name]
		if !ok || a.name == "*" {
			return nil, fmt.Errorf("unresolved dimension %q", a.name)
		}
		x := n + uint64(a.offset)
		if a.offset > 0 && x < n || a.offset < 0 && x > n || x == format.Undefined {
			return nil, fmt.Errorf("invalid dimension %s", a.name)
		}
		shape[i] = x
	}
	return shape, nil
}

func concrete(t *datatype) (format.Datatype, error) {
	dt := format.Datatype{Class: t.name}
	switch t.name {
	case "opaque":
		if t.size == 0 {
			return dt, errors.New("opaque creation requires size")
		}
		dt.Size = t.size
		if t.tag != nil {
			dt.Tag = *t.tag
		}
	case "reference":
		dt.Size = 8
	case "string":
		dt.UTF8 = t.charset != "ascii"
		dt.Variable = t.length <= 0
		if dt.Variable {
			dt.Size = 16
		} else {
			dt.Size = uint64(t.length)
			dt.Padding = 1
		}
	case "enum", "array", "vlen":
		if t.base == nil {
			return dt, errors.New("missing base type")
		}
		base, err := concrete(t.base)
		if err != nil {
			return dt, err
		}
		dt.Base = &base
		if t.name == "vlen" {
			dt.Size = 16
			break
		}
		if t.name == "array" {
			n, err := format.ByteSize(base.Size, t.shape, math.MaxUint32)
			if err != nil {
				return dt, err
			}
			dt.Size, dt.Shape = uint64(n), t.shape
			break
		}
		if base.Class != "int" && base.Class != "uint" {
			return dt, errors.New("enum requires an integer base")
		}
		dt.Size = base.Size
		dt.Members = make(map[string]uint64)
		for name, value := range t.members {
			raw, err := literal(base, json.Number(value))
			if err != nil {
				return dt, err
			}
			var buf [8]byte
			copy(buf[:], raw)
			dt.Members[name] = binary.LittleEndian.Uint64(buf[:])
		}
	case "compound":
		if len(t.fields) == 0 {
			return dt, errors.New("missing compound fields")
		}
		for _, name := range slices.Sorted(maps.Keys(t.fields)) {
			member, err := concrete(t.fields[name])
			if err != nil {
				return dt, err
			}
			if member.Size > math.MaxUint32-dt.Size {
				return dt, format.ErrUnsupported
			}
			dt.Fields = append(dt.Fields, format.Field{Name: name, Type: member, Offset: dt.Size})
			dt.Size += member.Size
		}
	default:
		for _, prefix := range []string{"uint", "int", "float"} {
			if suffix, ok := strings.CutPrefix(t.name, prefix); ok {
				width, err := strconv.Atoi(suffix)
				if err == nil && (width != 16 || prefix != "float") {
					dt.Class = prefix
					dt.Size = uint64(width / 8)
					return dt, nil
				}
			}
		}
		return dt, fmt.Errorf("expected concrete writable dtype, got %q", t.name)
	}
	return dt, nil
}

func literal(dt format.Datatype, x any) ([]byte, error) {
	if dt.Class == "string" {
		text, ok := x.(string)
		if !ok || !utf8.ValidString(text) || !dt.UTF8 && strings.IndexFunc(text, func(r rune) bool { return r > 127 }) >= 0 {
			return nil, format.ErrInvalid
		}
		if dt.Variable {
			return []byte(text), nil
		}
		if uint64(len(text)) > dt.Size || dt.Size > 1<<20 {
			return nil, format.ErrLimit
		}
		p := make([]byte, dt.Size)
		copy(p, text)
		return p, nil
	}
	n, ok := x.(json.Number)
	if !ok {
		return nil, errors.New("expected numeric default or fill")
	}
	width := int(dt.Size * 8)
	var raw uint64
	var err error
	switch dt.Class {
	case "uint":
		raw, err = strconv.ParseUint(n.String(), 10, width)
	case "int":
		var v int64
		v, err = strconv.ParseInt(n.String(), 10, width)
		raw = uint64(v)
	case "float":
		var v float64
		v, err = strconv.ParseFloat(n.String(), width)
		if width == 32 {
			raw = uint64(math.Float32bits(float32(v)))
		} else {
			raw = math.Float64bits(v)
		}
	default:
		return nil, format.ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	b := binary.LittleEndian.AppendUint64(nil, raw)[:dt.Size]
	if dt.BigEndian {
		slices.Reverse(b)
	}
	return b, nil
}

// Inputs are consumed only for explicitly named nodes. Reading them does
// not mutate the caller's slices. Validation-only patterns cannot invent names.
type Inputs struct {
	Dimensions map[string]uint64
	Values     map[string]*format.Values
	Rows       map[string]format.RowSource
	// Links maps absolute link names to targets for Create only.
	Links map[string]format.LinkTarget
	// Complete local name lists keyed by absolute object path.
	LinkOrder, AttributeOrder map[string][]string
}

func (s *Schema) Plan(in Inputs) (*format.Node, error) {
	return s.plan(planner{Inputs: in, root: s.document})
}

func (s *Schema) plan(p planner) (*format.Node, error) {
	in := &p.Inputs
	in.Values = maps.Clone(in.Values)
	in.Rows = maps.Clone(in.Rows)
	root, err := p.plan("/", p.root, false)
	if err != nil {
		return nil, err
	}
	if len(in.Values) > 0 {
		return nil, fmt.Errorf("unused input %q", slices.Sorted(maps.Keys(in.Values))[0])
	}
	if len(in.Rows) > 0 {
		return nil, fmt.Errorf("unused row source %q", slices.Sorted(maps.Keys(in.Rows))[0])
	}
	if err := root.AddLinks(in.Links); err != nil {
		return nil, err
	}
	if s.hasScales {
		if err := root.AddDimensionScales(p.prefix); err != nil {
			return nil, err
		}
	}
	if err := root.SetOrder(in.LinkOrder, false); err != nil {
		return nil, err
	}
	if err := root.SetOrder(in.AttributeOrder, true); err != nil {
		return nil, err
	}
	return root, nil
}

type planner struct {
	Inputs
	recording bool
	prefix    string
	root      map[string]any
	local     map[string]map[string]uint64
}

func (in planner) namedType(p string) (format.Datatype, error) {
	doc := in.root
	if link, ok := in.Links[p]; ok && link.Hard != "" {
		p = link.Hard
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(p, "/"), "/") {
		props, _ := doc["properties"].(map[string]any)
		doc, _ = props[part].(map[string]any)
	}
	if doc["kind"] != "datatype" {
		return format.Datatype{}, fmt.Errorf("%s: expected named datatype", p)
	}
	t, err := inlineType(doc["dtype"])
	if err != nil {
		return format.Datatype{}, err
	}
	return concrete(t)
}

func (in planner) plan(path string, doc map[string]any, attr bool) (*format.Node, error) {
	node := &format.Node{Children: map[string]*format.Node{}, Attrs: map[string]*format.Values{}}
	group := path == "/" || doc["kind"] == "group" || doc["properties"] != nil && doc["dtype"] == nil
	scales, err := parseScales(doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if scales != nil && (group || attr) {
		return nil, fmt.Errorf("%s: scale and axes require a dataset", path)
	}
	node.Scales = scales
	if doc["kind"] == "datatype" {
		if group || attr || doc["default"] != nil {
			return nil, fmt.Errorf("%s: invalid named datatype", path)
		}
		dt, err := in.namedType(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		node.Datatype = &dt
	} else if !group {
		if _, ok := in.Rows[path]; ok && attr {
			return nil, fmt.Errorf("%s: row source for attribute", path)
		}
		if attr && doc["storage"] != nil {
			return nil, fmt.Errorf("%s: storage is only valid for datasets", path)
		}
		if err := in.dataset(path, doc, node, attr); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if attr && node.Null {
			return nil, fmt.Errorf("%s: null attributes: %w", path, format.ErrUnsupported)
		}
	} else if attr || doc["dtype"] != nil || doc["storage"] != nil {
		return nil, fmt.Errorf("%s: expected group", path)
	}
	add := func(container map[string]any, isAttr bool) error {
		props, _ := container["properties"].(map[string]any)
		required, _ := container["required"].([]any)
		prefix := strings.TrimSuffix(path, "/") + "/"
		if isAttr {
			prefix += "@"
		}
		for _, name := range required {
			if _, ok := in.Links[prefix+name.(string)]; ok && !isAttr {
				continue
			}
			if props[name.(string)] == nil {
				return fmt.Errorf("%s%v: no concrete definition", prefix, name)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(props)) {
			childPath := prefix + name
			if _, ok := in.Links[childPath]; ok && !isAttr {
				if in.Values[childPath] != nil {
					return fmt.Errorf("%s: link conflicts with value", childPath)
				}
				continue
			}
			_, rows := in.Rows[childPath]
			if !slices.Contains(required, any(name)) && in.Values[childPath] == nil && !rows {
				requested := false
				for key := range in.Links {
					if strings.HasPrefix(key, childPath+"/") {
						requested = true
						break
					}
				}
				for key := range in.Rows {
					if strings.HasPrefix(key, childPath+"/") {
						requested = true
						break
					}
				}
				for key := range in.Values {
					if strings.HasPrefix(key, childPath+"/") {
						requested = true
						break
					}
				}
				if !requested {
					continue
				}
			}
			spec, ok := props[name].(map[string]any)
			if !ok {
				return fmt.Errorf("%s: no concrete definition", childPath)
			}
			child, err := in.plan(childPath, spec, isAttr)
			if err != nil {
				return err
			}
			if isAttr {
				node.Attrs[name] = child.Data
			} else {
				node.Children[name] = child
			}
		}
		return nil
	}
	if group {
		if err := add(doc, false); err != nil {
			return nil, err
		}
	}
	if attrs, ok := doc["attributes"].(map[string]any); ok {
		if attr {
			return nil, errors.New("attribute cannot have attributes")
		}
		if err := add(attrs, true); err != nil {
			return nil, err
		}
	}
	return node, nil
}

func (in planner) dataset(path string, doc map[string]any, node *format.Node, attr bool) error {
	if dims := in.local[path]; dims != nil {
		in.Dimensions = dims
	}
	t, err := parseType(doc["dtype"])
	if err != nil {
		return err
	}
	resolveType := func() (format.Datatype, error) {
		if t.committed == "" {
			return concrete(t)
		}
		dt, err := in.namedType(t.committed)
		dt.Committed = t.committed
		return dt, err
	}
	rawShape, present := doc["shape"]
	axes, err := parseShape(rawShape)
	if err != nil || !present {
		return errors.New("creation needs a concrete shape")
	}
	if axes == nil {
		_, hasDefault := doc["default"]
		if hasDefault || doc["storage"] != nil || in.Values[path] != nil {
			return errors.New("null dataset cannot have values or storage")
		}
		dt, err := resolveType()
		if err != nil {
			return err
		}
		node.Data = &format.Values{Type: dt}
		node.Null = true
		return nil
	}
	st, err := parseStorage(doc)
	if err != nil {
		return err
	}
	v := in.Values[path]
	supplied := v != nil
	if in.recording && st.unlimited&1 != 0 && !supplied {
		name := axes[0].name
		estimate, ok := in.Dimensions[name]
		if !ok {
			return fmt.Errorf("unresolved dimension %q", name)
		}
		node.ExpectedRows = estimate
		axes[0] = axis{}
	}
	shape, err := resolve(axes, in.Dimensions)
	if err != nil {
		return err
	}
	node.Chunks, err = resolve(st.chunks, in.Dimensions)
	if err != nil {
		return err
	}
	node.Deflate, node.Shuffle = st.deflate, st.shuffle
	node.Fletcher32 = st.fletcher32
	node.Unlimited = st.unlimited
	node.ScaleOffset = st.scaleOffset
	if v != nil {
		if v.Type.Size == 0 || (v.Type.Class == "array" || v.Type.Class == "enum" || v.Type.Class == "vlen") && v.Type.Base == nil {
			return format.ErrInvalid
		}
		delete(in.Values, path)
		if err := format.CheckType(v.Type); err != nil {
			return err
		}
		if v.Type.Committed != "" && v.Type.Committed != t.committed {
			return errors.New("supplied committed type differs from schema")
		}
		if t.committed != "" {
			copy := *v
			copy.Type.Committed = t.committed
			v = &copy
		} else if err := t.check(readType(v.Type)); err != nil {
			return err
		}
		if !slices.Equal(v.Shape, shape) {
			return errors.New("supplied shape differs from schema")
		}
	} else {
		dt, err := resolveType()
		if err != nil {
			return err
		}
		v = &format.Values{Type: dt, Shape: shape}
	}
	node.Data = v
	if st.fill != nil {
		switch {
		case v.Type.Variable:
			if st.fill != "" {
				return errors.New(`variable string fill must be ""`)
			}
			node.Fill = make([]byte, 16)
		case v.Type.Class == "vlen":
			if items, ok := st.fill.([]any); !ok || len(items) != 0 {
				return errors.New("variable sequence fill must be []")
			}
			node.Fill = make([]byte, 16)
		default:
			node.Fill, err = literal(v.Type, st.fill)
			if err != nil {
				return err
			}
		}
	}
	if rows, ok := in.Rows[path]; ok {
		if supplied || node.Unlimited != 0 || len(shape) == 0 || rows.Reader == nil || format.HasHeap(v.Type) || format.HasReferences(v.Type) {
			return errors.New("row source requires a fixed dataset without explicit values")
		}
		delete(in.Rows, path)
		node.Rows = &rows
		return nil
	}
	if supplied {
		return nil
	}
	fill := node.Fill
	if v.Type.Variable || v.Type.Class == "vlen" {
		// Values hold logical contents, not a packed heap descriptor.
		fill = nil
	}
	val, present := doc["default"]
	if present {
		fill, err = literal(v.Type, val)
		if err != nil {
			return err
		}
	}
	matchesFill := bytes.Equal(fill, node.Fill) || node.Fill == nil && len(bytes.Trim(fill, "\x00")) == 0
	if v.Type.Variable {
		matchesFill = len(fill) == 0
	}
	if !attr && len(shape) > 0 && (!present || matchesFill) {
		_, err := format.ByteSize(v.Type.Size, shape, math.MaxInt)
		node.FillOnly = true
		return err
	}
	n, err := format.ByteSize(v.Type.Size, shape, 64<<20)
	if err != nil {
		return err
	}
	if v.Type.Variable || v.Type.Class == "vlen" {
		if _, err := format.AllocateSequences(v, n/16, 64<<20); err != nil {
			return err
		}
		for i := range v.Variable {
			v.Variable[i] = fill
		}
	} else if fill != nil {
		v.Raw = bytes.Repeat(fill, n/len(fill))
	} else {
		v.Raw = make([]byte, n)
	}
	return nil
}

// Create targets an empty, caller-owned staging file. Publication remains
// the caller's responsibility after synchronization and validation succeed.
func (s *Schema) Create(f *os.File, in Inputs) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != 0 {
		return errors.New("creation requires an empty file")
	}
	root, err := s.Plan(in)
	if err != nil {
		return err
	}
	return s.WritePlan(f, root)
}

// WritePlan publishes a resolved tree to a fresh caller-owned staging file.
func (s *Schema) WritePlan(f *os.File, root *format.Node) error {
	n, err := format.Write(f, root)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return s.Validate(format.Source{Reader: f, Size: n, Limit: 64 << 20})
}
