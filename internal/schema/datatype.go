package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

// datatype describes both an observed type and a (possibly partial) constraint.
type datatype struct {
	size          uint64
	tag           *string
	committed     string
	name, charset string
	length        int64 // -1: variable; 0: unconstrained
	base          *datatype
	shape         []uint64
	fields        map[string]*datatype
	strict        bool
	members       map[string]string
}

func (t *datatype) scalar() bool {
	return t.name == "string" || strings.HasPrefix(t.name, "int") || strings.HasPrefix(t.name, "uint") || strings.HasPrefix(t.name, "float")
}

func readType(dt format.Datatype) *datatype {
	t := &datatype{name: dt.Class, committed: dt.Committed}
	switch t.name {
	case "opaque":
		t.size = dt.Size
		t.tag = &dt.Tag
	case "int", "uint", "float":
		t.name += strconv.FormatUint(dt.Size*8, 10)
	case "string":
		t.charset = "ascii"
		if dt.UTF8 {
			t.charset = "utf8"
		}
		t.length = int64(dt.Size)
		if dt.Variable {
			t.length = -1
		}
	case "array", "vlen", "enum":
		t.base = readType(*dt.Base)
		t.shape = dt.Shape
		if t.name != "enum" {
			break
		}
		t.members = map[string]string{}
		for key, n := range dt.Members {
			if dt.Base.Class == "uint" {
				t.members[key] = strconv.FormatUint(n, 10)
			} else {
				shift := 64 - dt.Base.Size*8
				t.members[key] = strconv.FormatInt(int64(n<<shift)>>shift, 10)
			}
		}
	case "compound":
		t.fields = map[string]*datatype{}
		for _, member := range dt.Fields {
			t.fields[member.Name] = readType(member.Type)
		}
	}
	return t
}

func unsignedNumber(raw any) (uint64, error) {
	n, ok := raw.(json.Number)
	if !ok {
		return 0, fmt.Errorf("expected a nonnegative integer, got %v", raw)
	}
	return strconv.ParseUint(n.String(), 10, 64)
}

func parseType(raw any) (*datatype, error) {
	if obj, ok := raw.(map[string]any); ok && len(obj) == 1 {
		if p, ok := obj["committed"].(string); ok {
			if !path.IsAbs(p) || p == "/" || path.Clean(p) != p || strings.ContainsRune(p, 0) || len(p) > 65536 {
				return nil, errors.New("expected absolute committed datatype path")
			}
			return &datatype{committed: p}, nil
		}
	}
	return inlineType(raw)
}

func inlineType(raw any) (*datatype, error) {
	obj, _ := raw.(map[string]any)
	name, _ := raw.(string)
	if obj != nil {
		name, _ = obj["type"].(string)
	}
	t := &datatype{name: name}
	switch name {
	case "int8", "int16", "int32", "int64", "uint8", "uint16", "uint32", "uint64", "float16", "float32", "float64", "integer", "number", "float", "compound", "vlen", "array", "string", "enum", "opaque", "bitfield", "reference", "time":
	default:
		return nil, fmt.Errorf("invalid dtype %v", raw)
	}
	for key, v := range obj {
		switch {
		case key == "type":
		case key == "size" && name == "opaque":
			n, err := unsignedNumber(v)
			if err != nil || n == 0 || n > math.MaxUint32 {
				return nil, errors.New("opaque size must be a positive 32-bit byte count")
			}
			t.size = n
		case key == "tag" && name == "opaque":
			tag, ok := v.(string)
			if !ok || len(tag) > format.MaxOpaqueTag || strings.ContainsRune(tag, 0) {
				return nil, fmt.Errorf("expected opaque tag of at most %d bytes without NUL", format.MaxOpaqueTag)
			}
			t.tag = &tag
		case key == "base" && (name == "vlen" || name == "array" || name == "enum"):
			base, err := inlineType(v)
			if err != nil {
				return nil, err
			}
			if name == "enum" && !strings.HasPrefix(base.name, "int") && !strings.HasPrefix(base.name, "uint") {
				return nil, errors.New("enum base must be an integer")
			}
			t.base = base
		case key == "shape" && name == "array":
			dims, _ := v.([]any)
			if len(dims) == 0 || len(dims) > 32 {
				return nil, errors.New("expected array datatype shape")
			}
			for _, d := range dims {
				n, err := unsignedNumber(d)
				if err != nil || n == 0 {
					return nil, errors.New("expected positive array datatype dimension")
				}
				t.shape = append(t.shape, n)
			}
		case key == "fields" && name == "compound":
			fields, ok := v.(map[string]any)
			if !ok {
				return nil, errors.New("fields must be a mapping")
			}
			t.fields = map[string]*datatype{}
			for k, val := range fields {
				field, err := inlineType(val)
				if err != nil {
					return nil, fmt.Errorf("field %q: %w", k, err)
				}
				t.fields[k] = field
			}
		case key == "additionalFields" && name == "compound":
			allow, ok := v.(bool)
			if !ok {
				return nil, errors.New("additionalFields must be boolean")
			}
			t.strict = !allow
		case key == "members" && name == "enum":
			members, ok := v.(map[string]any)
			if !ok {
				return nil, errors.New("members must be a mapping")
			}
			t.members = map[string]string{}
			for k, val := range members {
				n, ok := val.(json.Number)
				if !ok {
					return nil, errors.New("enum members must be integers")
				}
				if _, err := n.Int64(); err != nil {
					if _, err = unsignedNumber(n); err != nil {
						return nil, err
					}
				}
				t.members[k] = n.String()
			}
		case key == "length" && name == "string":
			if v == "variable" {
				t.length = -1
				continue
			}
			n, err := unsignedNumber(v)
			if err != nil || int64(n) <= 0 {
				return nil, errors.New("length must be positive or variable")
			}
			t.length = int64(n)
		case key == "charset" && name == "string":
			if v != "ascii" && v != "utf8" {
				return nil, errors.New("charset must be ascii or utf8")
			}
			t.charset = v.(string)
		default:
			return nil, fmt.Errorf("invalid %s datatype keyword %q", name, key)
		}
	}
	return t, nil
}

func (t *datatype) check(got *datatype) error {
	if got == nil {
		return fmt.Errorf("expected dtype %s on a dataset or attribute", t.name)
	}
	integer := strings.HasPrefix(got.name, "int") || strings.HasPrefix(got.name, "uint")
	float := strings.HasPrefix(got.name, "float")
	if !(t.name == got.name || t.name == "integer" && integer || t.name == "float" && float || t.name == "number" && (integer || float)) {
		return fmt.Errorf("expected dtype %s, found %s", t.name, got.name)
	}
	if t.base != nil {
		if err := t.base.check(got.base); err != nil {
			return fmt.Errorf("base: %w", err)
		}
	}
	if t.size != 0 && t.size != got.size {
		return fmt.Errorf("expected opaque size %d, found %d", t.size, got.size)
	}
	if t.tag != nil && (got.tag == nil || *t.tag != *got.tag) {
		return fmt.Errorf("expected opaque tag %q", *t.tag)
	}
	if t.shape != nil && !slices.Equal(t.shape, got.shape) {
		return fmt.Errorf("expected array datatype shape %v, found %v", t.shape, got.shape)
	}
	if t.charset != "" && t.charset != got.charset {
		return fmt.Errorf("expected %s, found %s", t.charset, got.charset)
	}
	if t.length != 0 && t.length != got.length {
		return fmt.Errorf("expected string length %d, found %d", t.length, got.length)
	}
	for k, v := range t.members {
		if got.members[k] != v {
			return fmt.Errorf("expected enum member %s=%s", k, v)
		}
	}
	for k, field := range t.fields {
		if got.fields[k] == nil {
			return fmt.Errorf("missing compound field %q", k)
		}
		if err := field.check(got.fields[k]); err != nil {
			return fmt.Errorf("field %q: %w", k, err)
		}
	}
	if t.strict && len(t.fields) != len(got.fields) {
		return errors.New("unexpected compound fields")
	}
	return nil
}
