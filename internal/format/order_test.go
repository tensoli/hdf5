package format

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCreationOrder(t *testing.T) {
	for _, kind := range []string{"nc4", "nc7"} {
		for _, count := range []int{3, 80} {
			t.Run(fmt.Sprintf("%s/%d", kind, count), func(t *testing.T) {
				dir := t.TempDir()
				cdl, original := filepath.Join(dir, "order.cdl"), filepath.Join(dir, "order.nc")
				var doc, data strings.Builder
				doc.WriteString("netcdf order {\nvariables:\n")
				root := &Node{Children: map[string]*Node{}}
				if kind == "nc7" {
					root.Attrs = map[string]*Values{"_nc3_strict": denseNumber(1)}
				}
				var links, attrs []string
				for i := count; i > 0; i-- {
					name := fmt.Sprintf("v%03d", i)
					links = append(links, name)
					root.Children[name] = &Node{Data: denseNumber(i)}
					fmt.Fprintf(&doc, "int %s ;\n", name)
					fmt.Fprintf(&data, "%s = %d ;\n", name, i)
				}
				first := root.Children[links[0]]
				first.Attrs = map[string]*Values{}
				for i := count; i > 0; i-- {
					name := fmt.Sprintf("a%03d", i)
					attrs = append(attrs, name)
					first.Attrs[name] = denseNumber(i)
					fmt.Fprintf(&doc, "%s:%s = %d ;\n", links[0], name, i)
				}
				if err := os.WriteFile(cdl, []byte(doc.String()+"data:\n"+data.String()+"}\n"), 0600); err != nil {
					t.Fatal(err)
				}
				referenceTool(t, "ncgen", "-k", kind, "-o", original, cdl)
				root.linkOrder = links
				first.attrOrder = attrs
				file := writeTestFile(t, root)
				for _, path := range []string{original, file} {
					m := inspectFile(t, path)
					if !slices.Equal(at(t, m, "/").LinkOrder, links) || !slices.Equal(at(t, m, "/"+links[0]).AttributeOrder, attrs) {
						t.Fatal("wrong creation order", path)
					}
				}
				for _, args := range [][]string{{"-k"}, nil} {
					dump := func(path string) string {
						out := string(referenceTool(t, "ncdump", append(args, path)...))
						if len(args) == 0 {
							_, out, _ = strings.Cut(out, "{")
						}
						return strings.Join(strings.Fields(out), " ")
					}
					if want, got := dump(original), dump(file); got != want || got == "" {
						t.Fatalf("want %.350s, got %.350s", want, got)
					}
				}
				out := string(referenceTool(t, "h5dump", "-H", "-q", "creation_order", file))
				for _, names := range [][]string{links, attrs} {
					rest := out
					for _, name := range names {
						var found bool
						_, rest, found = strings.Cut(rest, `"`+name+`"`)
						if !found {
							t.Fatalf("out of order: %s", name)
						}
					}
				}
				if count > 8 {
					checkOrderCorruption(t, file)
				}
			})
		}
	}
}

func checkOrderCorruption(t *testing.T, file string) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []byte{6, 9} {
		b := bytes.Clone(data)
		off := bytes.Index(b, append([]byte("BTHD\x00"), kind))
		if off < 0 {
			t.Fatal("missing order index", kind)
		}
		h := b[off : off+38]
		root := binary.LittleEndian.Uint64(h[16:])
		// Damage the first internal separator's heap ID, then reseal so
		// the reader must compare it with the name index.
		width := int(binary.LittleEndian.Uint16(h[10:]))
		count := int(binary.LittleEndian.Uint16(h[24:]))
		node := b[root : root+uint64(6+width*count+9*(count+1)+4)]
		if kind == 6 {
			node[14] ^= 1
		} else {
			node[6] ^= 1
		}
		binary.LittleEndian.PutUint32(node[len(node)-4:], Checksum(node[:len(node)-4]))
		_, err := Inspect(Source{bytes.NewReader(b), uint64(len(b)), 1 << 20}, 1<<20)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "creation order index") {
			t.Fatal(kind, err)
		}
	}
}
