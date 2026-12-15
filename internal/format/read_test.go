package format

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func sourceFile(t *testing.T, path string) Source {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return Source{f, uint64(info.Size()), 1 << 20}
}

func getValues(t *testing.T, name, path string, sel *Selection) *Values {
	t.Helper()
	src := sourceFile(t, fixturePath(name))
	m, err := Inspect(src, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	v, err := m.Read(src, path, sel, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTISValues(t *testing.T) {
	v := getValues(t, "tis-sir", "/ms/method/yaml", &Selection{Start: []uint64{254}, Count: []uint64{4}})
	if !bytes.Equal(v.Raw, []byte{32, 32, 115, 108}) {
		t.Fatal(v.Raw)
	}
	v = getValues(t, "tis-sir", "/ms/method/1/definition/data_format", nil)
	if text, err := v.Strings(); err != nil || !slices.Equal(text, []string{"Centroid"}) {
		t.Fatal(text, err)
	}
	v = getValues(t, "tis-mrm", "/ms/raw", nil)
	if len(v.Variable) != 1 || !bytes.Equal(v.Variable[0], []byte{0, 25}) {
		t.Fatal(v.Variable)
	}
	v = getValues(t, "tis-mrm", "/ms/function/1/channels/definition", nil)
	product, err := v.Field("product_mz")
	if err != nil {
		t.Fatal(err)
	}
	if mz, err := Numbers[float64](product); err != nil || !slices.Equal(mz, []float64{34, 28}) {
		t.Fatal(mz, err)
	}
	v = getValues(t, "tis-profile", "/ms/function/1/continuum/raw_index", nil)
	if raw, err := Numbers[uint64](v); err != nil || !slices.Equal(raw, []uint64{0, 2}) {
		t.Fatal(raw, err)
	}
	if _, err := Numbers[float64](v); !errors.Is(err, ErrInvalid) {
		t.Fatal("lossy conversion permitted")
	}
}

func TestPDASelection(t *testing.T) {
	v := getValues(t, "tup-boundary", "/pda/scan", &Selection{Start: []uint64{127, 0}, Count: []uint64{2, 2}})
	values, err := Numbers[float64](v)
	if err != nil || !slices.Equal(values, []float64{42.999999966666664, -1.3333333333333333, 43.333333366666665, -1.3333333333333333}) {
		t.Fatal(values, err)
	}
	v = getValues(t, "tup-boundary", "/pda/channel_1", &Selection{[]uint64{0}, []uint64{3}, []uint64{64}})
	if trace, err := Numbers[float64](v); err != nil || !slices.Equal(trace, []float64{2, 34, 66}) {
		t.Fatal(trace, err)
	}
	v = getValues(t, "tup-pda", "/pda/scan", &Selection{Start: []uint64{0, 1}, Count: []uint64{2, 1}})
	if col, err := Numbers[float64](v); err != nil || !slices.Equal(col, []float64{-2, -2}) {
		t.Fatal(col, err)
	}
}

func TestSelectionLimits(t *testing.T) {
	src := sourceFile(t, fixturePath("tup-boundary"))
	m, err := Inspect(src, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, sel := range []Selection{
		{Start: []uint64{128}, Count: []uint64{2}},
		{[]uint64{0}, []uint64{2}, []uint64{math.MaxUint64}},
		{[]uint64{0}, []uint64{1}, []uint64{0}},
		{},
	} {
		if _, err := m.Read(src, "/pda/channel_1", &sel, 1<<20); !errors.Is(err, ErrInvalid) {
			t.Fatal(sel, err)
		}
	}
	if _, err := m.Read(src, "/pda/scan", nil, 16); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	src.Limit = 2048
	if _, err := m.Read(src, "/pda/scan", nil, 1<<20); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func TestReferencePayloads(t *testing.T) {
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			file := fixturePath(tc.name)
			src := sourceFile(t, file)
			m := inspectFile(t, file)
			dir := t.TempDir()
			args := []string{"-L", "-m", "1"}
			switch tc.name {
			case "tup-pda":
				args = append(args, "-l", "/pda/scan:CHUNK=2x2", "-l", "/pda/channel_1:CHUNK=2")
			case "tup-boundary":
				args = append(args, "-l", "/pda/scan:CHUNK=128x2", "-l", "/pda/channel_1:CHUNK=128")
			case "tis-profile", "tis-sir":
				args = append(args, "-l", "/ms/method/header:CHUNK=256", "-l", "/ms/method/yaml:CHUNK=256")
			case "tup-graph":
				args = append(args, "-f", "/sm/sample_temperature:FLET", "-l", "/sm/sample_temperature:CHUNK=1")
			}
			dest := filepath.Join(dir, "copy.hd5")
			referenceTool(t, "h5repack", append(args, file, dest)...)
			copySrc := sourceFile(t, dest)
			repacked := inspectFile(t, dest)
			var walk func(string, *Object)
			walk = func(path string, o *Object) {
				if o.Dataset == nil {
					for name, link := range o.Links {
						walk(path+"/"+name, m.Objects[link.Address])
					}
					return
				}
				oracle := filepath.Join(dir, "values")
				referenceTool(t, "h5dump", "-b", "FILE", "-o", oracle, "-d", path, file)
				want, err := os.ReadFile(oracle)
				if err != nil {
					t.Fatal(err)
				}
				for _, input := range []struct {
					meta *Metadata
					src  Source
				}{{m, src}, {repacked, copySrc}} {
					got, err := input.meta.Read(input.src, path, nil, 4<<20)
					if err != nil {
						t.Errorf("%s v%d: %v", path, input.meta.Version, err)
						continue
					}
					data := got.Raw
					if got.Variable != nil {
						data = bytes.Join(got.Variable, nil)
					}
					if !bytes.Equal(data, want) {
						t.Errorf("%s v%d: got %d bytes, expected %d, first values %x vs %x", path, input.meta.Version, len(data), len(want), data[:min(20, len(data))], want[:min(20, len(want))])
					}
				}
			}
			walk("", m.Objects[m.Root])
		})
	}
}

func TestPartialReadSkipsDamagedChunk(t *testing.T) {
	b, err := os.ReadFile(fixturePath("tup-boundary"))
	if err != nil {
		t.Fatal(err)
	}
	src := Source{bytes.NewReader(b), uint64(len(b)), 1 << 20}
	m, err := Inspect(src, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	// The first compressed scan chunk starts here in the original file.
	b[13545] ^= 1
	const path = "/pda/scan"
	ds, v, err := m.Preview(src, path, 10, 0)
	if err != nil || v != nil || ds.Space.Shape[0] != 129 {
		t.Fatal("preview read a large dataset", err)
	}
	last := Selection{Start: []uint64{128, 0}, Count: []uint64{1, 2}}
	if _, err := m.Read(src, path, &last, 1<<20); err != nil {
		t.Fatal(err)
	}
	var location *Error
	if _, err := m.Read(src, path, nil, 1<<20); !errors.As(err, &location) || location.Offset != 13545 || location.Path != path {
		t.Fatal("missing corrupt chunk error", err)
	}
}

func TestCompactAndByteOrder(t *testing.T) {
	ds := &Dataset{Type: Datatype{Class: "uint", Size: 2, BigEndian: true}, Space: Dataspace{Shape: []uint64{2, 3}},
		Layout: "compact", Size: 12, Compact: []byte{0, 1, 0, 2, 0, 3, 0, 4, 0, 5, 1, 6}}
	m := Metadata{Root: 1, Objects: map[uint64]*Object{1: {Links: map[string]Link{"data": {Address: 2}, "alias": {Soft: "/data"}, "loop": {Soft: "loop"}, "other": {External: "other.h5"}}}, 2: {Dataset: ds}}}
	if _, err := m.Lookup("/loop"); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err := m.Lookup("/other"); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	v, err := m.Read(Source{Limit: 32}, "alias", &Selection{[]uint64{0, 0}, []uint64{2, 2}, []uint64{1, 2}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if nums, err := Numbers[uint16](v); err != nil || !slices.Equal(nums, []uint16{1, 3, 4, 262}) {
		t.Fatal(nums, err)
	}
}

func TestFilterErrors(t *testing.T) {
	ds := &Dataset{Filters: []Filter{{ID: 3}, {ID: 32000}}}
	raw := []byte{0, 0, 192, 64, 64, 192, 64, 192}
	if _, err := unfilter(raw, ds, 0, 4, 32); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := unfilter(raw, ds, 2, 4, 32); err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	if _, err := unfilter(raw, ds, 2, 4, 32); !errors.Is(err, ErrChecksum) {
		t.Fatal(err)
	}
}

func FuzzScaleOffset(f *testing.F) {
	f.Add([]byte{1, 0, 0, 0, 8, 0, 0, 0, 0, 0, 0, 0, 64, 0, 0, 0, 0, 0, 0, 0, 0, 0}, uint8(2))
	f.Fuzz(func(t *testing.T, data []byte, count uint8) {
		n := int(count) * 8
		b, err := decimalFloats(data, []uint32{0, 7, uint32(count), 1, 8, 0, 0, 1, 0, 0}, Datatype{Class: "float", Size: 8}, n)
		if err == nil && len(b) != n {
			t.Fatal(len(b))
		}
	})
}
