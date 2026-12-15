package schema

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	js "github.com/santhosh-tekuri/jsonschema/v6"
)

var dimensionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

type axis struct {
	name   string
	size   uint64
	offset int64
}

func parseShape(raw any) ([]axis, error) {
	if raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok || len(list) > 32 {
		return nil, fmt.Errorf("invalid HDF5 shape %v", raw)
	}
	result := make([]axis, len(list))
	for i, value := range list {
		name, ok := value.(string)
		if !ok {
			size, err := unsignedNumber(value)
			if err != nil {
				return nil, fmt.Errorf("invalid shape: %w", err)
			}
			result[i].size = size
			continue
		}
		if pos := strings.IndexAny(name, "+-"); pos >= 0 {
			offset, err := strconv.ParseInt(name[pos:], 10, 64)
			if err != nil || name[:pos] == "*" {
				return nil, fmt.Errorf("invalid shape expression %q", name)
			}
			result[i].offset = offset
			name = name[:pos]
		}
		if name != "*" && !dimensionName.MatchString(name) {
			return nil, fmt.Errorf("invalid dimension %q", name)
		}
		result[i].name = name
	}
	return result, nil
}

type declaration struct {
	path string
	rule *js.Schema
}
type declarations map[string]declaration
type symbol struct{ path, name string }
type binding struct {
	size uint64
	path string
}
type bindings map[symbol]binding

func (c *constraint) matchShape(o *object, path string, scope declarations, values bindings) error {
	if o.dtype == nil {
		return fmt.Errorf("shape requires a dataset or attribute")
	}
	if (o.shape == nil) != (c.shape == nil) {
		return fmt.Errorf("expected null dataspace: %t, found: %t", c.shape == nil, o.shape == nil)
	}
	if len(o.shape) != len(c.shape) {
		return fmt.Errorf("expected rank %d, found shape %v", len(c.shape), o.shape)
	}
	for i, a := range c.shape {
		n := o.shape[i]
		switch a.name {
		case "*":
			continue
		case "":
			if a.size != n {
				return fmt.Errorf("dimension %d expected %d, found %d", i, a.size, n)
			}
			continue
		}
		size := n - uint64(a.offset)
		if a.offset > 0 && size > n || a.offset < 0 && size < n {
			return fmt.Errorf("invalid extent %d for %s%+d", n, a.name, a.offset)
		}
		decl, explicit := scope[a.name]
		if !explicit {
			decl.path = path[:strings.LastIndexByte(path, '/')]
		}
		key := symbol{decl.path, a.name}
		if prev, found := values[key]; found {
			if prev.size != size {
				return fmt.Errorf("dimension %s expected %d from %s, found %d", a.name, prev.size, prev.path, size)
			}
		} else {
			if decl.rule != nil {
				if err := decl.rule.Validate(json.Number(strconv.FormatUint(size, 10))); err != nil {
					return fmt.Errorf("dimension %s=%d: %w", a.name, size, err)
				}
			}
			values[key] = binding{size, path}
		}
	}
	return nil
}
