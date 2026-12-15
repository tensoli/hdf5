package hdf5_test

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tensoli/hdf5"
)

func createdSource(t *testing.T, doc map[string]any, in hdf5.Inputs) (string, hdf5.Source) {
	t.Helper()
	s, err := hdf5.Compile(doc)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "created.h5"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if err := s.Create(f, in); err != nil {
		t.Fatal(err)
	}
	stat, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	return f.Name(), hdf5.Source{Reader: f, Size: uint64(stat.Size()), Limit: 1 << 20}
}

func TestDimensionScales(t *testing.T) {
	const definition = `{"required":["x","alt","grid","run"],"properties":{
		"x":{"shape":[2],"dtype":"int32","scale":"time"},
		"alt":{"shape":[3],"dtype":"float32","scale":"distance"},
		"grid":{"shape":[2,3],"dtype":"int32","axes":[{"label":"clock","scales":["/x","/alt"]},{}]},
		"run":{"required":["trace"],"properties":{"trace":{"shape":[2],"dtype":"int32","axes":[{"scales":["/x"]}]}}}
	}}`
	var doc map[string]any
	if err := json.Unmarshal([]byte(definition), &doc); err != nil {
		t.Fatal(err)
	}
	file, src := createdSource(t, doc, hdf5.Inputs{Links: map[string]hdf5.LinkTarget{"/alias": {Hard: "/x"}}})
	r, err := hdf5.Inspect(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	grid, err := r.DimensionScales("/grid", 1<<20)
	if err != nil || grid.IsScale || len(grid.Axes) != 2 || grid.Axes[0].Label != "clock" ||
		!slices.Equal(grid.Axes[0].Scales, []string{"/alias", "/alt"}) || len(grid.Axes[1].Scales) != 0 || grid.Axes[1].Label != "" {
		t.Fatal(grid, err)
	}
	x, err := r.DimensionScales("/x", 1<<20)
	if err != nil || !x.IsScale || x.Name != "time" || len(x.Axes) != 1 {
		t.Fatal(x, err)
	}
	if _, err = r.DimensionScales("/grid", 1); !errors.Is(err, hdf5.ErrLimit) {
		t.Fatal(err)
	}
	if _, err = r.DimensionScales("/run", 1<<20); !errors.Is(err, hdf5.ErrInvalid) {
		t.Fatal(err)
	}
	for _, change := range [][3]string{{"clock", "sample", "/grid"}, {`"/x","/alt"`, `"/alt","/x"`, "/grid"}, {"time", "epoch", "/x"}} {
		var mismatch map[string]any
		if err = json.Unmarshal([]byte(strings.Replace(definition, change[0], change[1], 1)), &mismatch); err != nil {
			t.Fatal(err)
		}
		s, err := hdf5.Compile(mismatch)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Validate(src); err == nil || !strings.Contains(err.Error(), change[2]) {
			t.Fatalf("mismatch %v: %v", change, err)
		}
	}
	t.Run("native", func(t *testing.T) { checkNative(t, "check-scales.c", file) })
}

func TestNetCDFScaleOutput(t *testing.T) {
	if _, err := exec.LookPath("ncdump"); err != nil {
		t.Skip(err)
	}
	for _, model := range []string{"netCDF-4", "netCDF-4 classic model"} {
		t.Run(model, func(t *testing.T) {
			x := map[string]any{"shape": []any{"X"}, "dtype": "int32", "scale": "x"}
			storage := map[string]any{"chunks": []any{1, 2}, "shuffle": true, "deflate": 2, "fletcher32": true, "unlimited": []any{"T"}}
			xDim, signal := "x = 3 ;", "signal = 1, 2, 3, 4, 5, 6 ;"
			if model == "netCDF-4" {
				x["storage"] = map[string]any{"chunks": []any{2}, "unlimited": []any{"X"}}
				storage["unlimited"] = []any{"X", "T"}
				xDim, signal = "x = UNLIMITED ; // (3 currently)", "signal = {1, 2, 3}, {4, 5, 6} ;"
			}
			doc := map[string]any{
				"required": []any{"time", "x", "signal"},
				"properties": map[string]any{
					"time": map[string]any{"shape": []any{"T"}, "dtype": "int32", "scale": "time", "storage": map[string]any{"chunks": []any{2}, "unlimited": []any{"T"}}},
					"x":    x,
					"signal": map[string]any{"shape": []any{"T", "X"}, "dtype": "int32",
						"storage": storage,
						"axes": []any{
							map[string]any{"scales": []any{"/time"}}, map[string]any{"scales": []any{"/x"}},
						}},
				},
			}
			if model == "netCDF-4 classic model" {
				doc["attributes"] = map[string]any{"required": []any{"_nc3_strict"}, "properties": map[string]any{"_nc3_strict": map[string]any{"dtype": "int32", "shape": []any{}, "default": 1}}}
			}
			ints := func(shape []uint64, data ...int32) *hdf5.Values {
				v := &hdf5.Values{Type: hdf5.Datatype{Class: "int", Size: 4}, Shape: shape}
				for _, n := range data {
					v.Raw = binary.LittleEndian.AppendUint32(v.Raw, uint32(n))
				}
				return v
			}
			file, _ := createdSource(t, doc, hdf5.Inputs{
				Dimensions:     map[string]uint64{"T": 2, "X": 3},
				LinkOrder:      map[string][]string{"/": {"time", "x", "signal"}},
				AttributeOrder: map[string][]string{"/time": {"NAME", "CLASS", "REFERENCE_LIST"}},
				Values: map[string]*hdf5.Values{
					"/time": ints([]uint64{2}, 10, 20), "/x": ints([]uint64{3}, 2, 4, 6),
					"/signal": ints([]uint64{2, 3}, 1, 2, 3, 4, 5, 6),
				}})
			out, err := exec.Command("ncdump", "-k", file).CombinedOutput()
			if err != nil || strings.TrimSpace(string(out)) != model {
				t.Fatalf("%v: %s", err, out)
			}
			out, err = exec.Command("ncdump", "-s", file).CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			s := strings.Join(strings.Fields(string(out)), " ")
			if !strings.Contains(s, `signal:_Fletcher32 = "true"`) {
				t.Fatal(s)
			}
			for _, want := range []string{"time = UNLIMITED ; // (2 currently)", xDim, "int signal(time, x)", "int time(time)", "int x(x)", "time = 10, 20 ;", "x = 2, 4, 6 ;", signal} {
				if !strings.Contains(s, want) {
					t.Fatalf("missing %q: %s", want, s)
				}
			}
		})
	}
}
