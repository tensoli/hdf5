package schema

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/tensoli/hdf5/internal/format"
)

func parseScales(doc map[string]any) (*format.DimensionScales, error) {
	name, scale := doc["scale"]
	raw, axes := doc["axes"]
	if !scale && !axes {
		return nil, nil
	}
	if kind, ok := doc["kind"]; ok && kind != "dataset" {
		return nil, errors.New("scale and axes require a dataset")
	}
	shape, shaped := doc["shape"]
	if shaped && shape == nil {
		return nil, errors.New("dimension scales require a non-null dataspace")
	}
	d := &format.DimensionScales{IsScale: scale}
	if scale {
		s, ok := name.(string)
		if !ok || strings.ContainsRune(s, 0) {
			return nil, errors.New("scale must be a string without NUL")
		}
		d.Name = s
	}
	if !axes {
		return d, nil
	}
	list, ok := raw.([]any)
	if !ok || len(list) > 32 {
		return nil, errors.New("axes must be a list of at most 32 entries")
	}
	if shaped {
		dims, err := parseShape(shape)
		if err != nil || len(dims) != len(list) {
			return nil, errors.New("axes rank differs from shape")
		}
	}
	d.Axes = make([]format.Axis, len(list))
	for i, value := range list {
		m, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("axes[%d] must be a mapping", i)
		}
		for key, v := range m {
			switch key {
			case "label":
				label, ok := v.(string)
				if !ok || strings.ContainsRune(label, 0) {
					return nil, fmt.Errorf("axes[%d].label must be a string without NUL", i)
				}
				d.Axes[i].Label = label
			case "scales":
				names, ok := v.([]any)
				if !ok {
					return nil, fmt.Errorf("axes[%d].scales must be a list", i)
				}
				if scale && len(names) > 0 {
					return nil, fmt.Errorf("axes[%d].scales: scales cannot have attached scales", i)
				}
				seen := make(map[string]bool)
				for _, entry := range names {
					p, ok := entry.(string)
					if !ok || p == "/" || !path.IsAbs(p) || path.Clean(p) != p || strings.ContainsRune(p, 0) || seen[p] {
						return nil, fmt.Errorf("axes[%d].scales requires unique absolute dataset paths", i)
					}
					seen[p] = true
					d.Axes[i].Scales = append(d.Axes[i].Scales, p)
				}
			default:
				return nil, fmt.Errorf("unknown axes[%d] setting %q", i, key)
			}
		}
	}
	return d, nil
}

func plannedScales(root *format.Node, prefix string) func(string, *format.DimensionScales) error {
	return func(path string, want *format.DimensionScales) error {
		n := root
		for name := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
			n = n.Children[name]
			if n == nil {
				return format.ErrInvalid
			}
		}
		if n.Data == nil || n.Null {
			return format.ErrInvalid
		}
		var got format.DimensionScales
		if n.Scales != nil {
			got = *n.Scales
		}
		if got.Axes == nil && want.Axes != nil {
			got.Axes = make([]format.Axis, len(n.Data.Shape))
		}
		return matchScales(&got, want, func(actual, expected string) bool {
			return actual == prefix+expected
		})
	}
}

func matchScales(got, want *format.DimensionScales, same func(string, string) bool) error {
	if want.IsScale && (!got.IsScale || got.Name != want.Name) {
		return fmt.Errorf("expected dimension scale %q", want.Name)
	}
	if want.Axes == nil {
		return nil
	}
	if len(got.Axes) != len(want.Axes) {
		return fmt.Errorf("expected %d axes, found %d", len(want.Axes), len(got.Axes))
	}
	for i, axis := range want.Axes {
		a := got.Axes[i]
		if a.Label != axis.Label {
			return fmt.Errorf("axis %d expected label %q, found %q", i, axis.Label, a.Label)
		}
		if len(a.Scales) != len(axis.Scales) {
			return fmt.Errorf("axis %d expected scales %v, found %v", i, axis.Scales, a.Scales)
		}
		for j, p := range axis.Scales {
			if !same(a.Scales[j], p) {
				return fmt.Errorf("axis %d expected scale %q, found %q", i, p, a.Scales[j])
			}
		}
	}
	return nil
}
