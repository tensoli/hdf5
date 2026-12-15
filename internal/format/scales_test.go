package format

import (
	"errors"
	"strings"
	"testing"
)

func TestMalformedScaleAssociations(t *testing.T) {
	file := netCDFFile(t, "classic")
	src := sourceFile(t, file)
	for _, tc := range []struct {
		name, path string
		change     func(map[string]Attribute)
	}{
		{"missing reverse", "/t", func(a map[string]Attribute) { delete(a, "REFERENCE_LIST") }},
		{"unmarked scale", "/t", func(a map[string]Attribute) { delete(a, "CLASS") }},
		{"wrong dimension", "/t", func(a map[string]Attribute) { a["REFERENCE_LIST"].Raw[8] = 1 }},
		{"wrong rank", "/sample", func(a map[string]Attribute) { a["DIMENSION_LIST"].Space.Shape[0] = 1 }},
		{"bad labels", "/sample", func(a map[string]Attribute) { a["DIMENSION_LABELS"] = a["units"] }},
		{"missing forward", "/sample", func(a map[string]Attribute) { delete(a, "DIMENSION_LIST") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := inspectFile(t, file)
			tc.change(at(t, m, tc.path).Attributes)
			budget := uint64(1 << 20)
			p := "/sample"
			if tc.name == "missing forward" {
				p = "/t"
			}
			_, err := m.DimensionScales(src, p, &budget)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), p) {
				t.Fatal(err)
			}
		})
	}
}
