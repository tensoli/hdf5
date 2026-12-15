package hdf5_test

import (
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tensoli/hdf5"
)

func checkBench(b *testing.B, err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func benchSource(b *testing.B, path string) hdf5.Source {
	f, err := os.Open(path)
	checkBench(b, err)
	b.Cleanup(func() { f.Close() })
	info, err := f.Stat()
	checkBench(b, err)
	return hdf5.Source{Reader: f, Size: uint64(info.Size()), Limit: 64 << 20}
}

func BenchmarkMatrix(b *testing.B) {
	const rows, cols, batch = 1024, 512, 64
	raw := make([]byte, rows*cols*8)
	for i := range len(raw) / 8 {
		binary.LittleEndian.PutUint64(raw[i*8:], math.Float64bits(math.Sin(float64(i%cols)/32)))
	}
	dt := hdf5.Datatype{Class: "float", Size: 8}
	values := &hdf5.Values{Type: dt, Shape: []uint64{rows, cols}, Raw: raw}
	input := hdf5.Inputs{Dimensions: map[string]uint64{"N": rows}, Values: map[string]*hdf5.Values{"/data": values}}
	for _, tc := range []struct {
		name    string
		storage map[string]any
	}{
		{"Contiguous", map[string]any{}},
		{"Filtered", map[string]any{"chunks": []int{128, cols}, "unlimited": []string{"N"}, "shuffle": true, "deflate": 4}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s, err := hdf5.Compile(map[string]any{
				"required":   []string{"data"},
				"properties": map[string]any{"data": map[string]any{"dtype": "float64", "shape": []any{"N", cols}, "storage": tc.storage}},
			})
			checkBench(b, err)
			write := func(b *testing.B, path string, stream bool) {
				f, err := os.Create(path)
				checkBench(b, err)
				if stream {
					r, err := s.Begin(f, hdf5.Inputs{Dimensions: map[string]uint64{"N": 0}})
					checkBench(b, err)
					for p := range len(raw) / (batch * cols * 8) {
						const n = batch * cols * 8
						err = r.Append(map[string]*hdf5.Values{"/data": {Type: dt, Shape: []uint64{batch, cols}, Raw: raw[p*n : (p+1)*n]}})
						checkBench(b, err)
					}
					checkBench(b, r.Finish())
				} else {
					checkBench(b, s.Create(f, input))
				}
				checkBench(b, f.Close())
			}
			path := filepath.Join(b.TempDir(), "matrix.h5")
			write(b, path, false)
			src := benchSource(b, path)
			r, err := hdf5.Inspect(src, src.Limit)
			checkBench(b, err)
			b.Run("Inspect", func(b *testing.B) {
				for b.Loop() {
					if _, err := hdf5.Inspect(src, src.Limit); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("Validate", func(b *testing.B) {
				for b.Loop() {
					if err := s.Validate(src); err != nil {
						b.Fatal(err)
					}
				}
			})
			for _, read := range []struct {
				name string
				sel  *hdf5.Selection
				size int
			}{
				{"Full", nil, len(raw)},
				{"Boundary", &hdf5.Selection{Start: []uint64{127, 0}, Count: []uint64{2, cols}}, 2 * cols * 8},
			} {
				b.Run(read.name, func(b *testing.B) {
					b.SetBytes(int64(read.size))
					for b.Loop() {
						v, err := r.Read("/data", read.sel, src.Limit)
						if err != nil || len(v.Raw) != read.size {
							b.Fatalf("read: %v", err)
						}
					}
				})
			}
			for _, name := range []string{"Create", "Record"} {
				if name == "Record" && tc.storage["chunks"] == nil {
					continue
				}
				b.Run(name, func(b *testing.B) {
					out := filepath.Join(b.TempDir(), "out.h5")
					b.SetBytes(int64(len(raw)))
					for b.Loop() {
						write(b, out, name == "Record")
					}
					info, err := os.Stat(out)
					checkBench(b, err)
					b.ReportMetric(float64(info.Size()), "file-B")
				})
			}
		})
	}
}

func BenchmarkNetCDF(b *testing.B) {
	if _, err := exec.LookPath("ncgen"); err != nil {
		b.Skip("ncgen unavailable")
	}
	path := filepath.Join(b.TempDir(), "classic.nc")
	cmd := exec.Command("ncgen", "-k", "nc7", "-o", path, "../testdata/netcdf/classic.cdl")
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("%v: %s", err, out)
	}
	src := benchSource(b, path)
	for b.Loop() {
		r, err := hdf5.Inspect(src, src.Limit)
		if err != nil {
			b.Fatal(err)
		}
		if _, err = r.DimensionScales("/sample", src.Limit); err != nil {
			b.Fatal(err)
		}
		if _, err = r.Read("/sample", nil, src.Limit); err != nil {
			b.Fatal(err)
		}
	}
}
