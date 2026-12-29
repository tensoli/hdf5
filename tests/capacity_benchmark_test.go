package hdf5_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tensoli/hdf5"
)

func BenchmarkRecordingCapacity(b *testing.B) {
	for _, tc := range []struct {
		name                        string
		rows, columns, chunk, batch int
	}{
		{"Graph", 36000, 3, 256, 100},
		{"Scan", 4096, 1024, 64, 32},
	} {
		b.Run(tc.name, func(b *testing.B) {
			s, err := hdf5.Compile(map[string]any{
				"required": []string{"time", "signal"},
				"properties": map[string]any{
					"time":   map[string]any{"dtype": "float64", "shape": []any{"N"}, "storage": map[string]any{"chunks": []int{tc.chunk}, "unlimited": []string{"N"}}},
					"signal": map[string]any{"dtype": "float32", "shape": []any{"N", tc.columns}, "storage": map[string]any{"chunks": []int{tc.chunk, tc.columns}, "unlimited": []string{"N"}}},
				},
			})
			checkBench(b, err)
			batch := map[string]*hdf5.Values{
				"/time":   {Type: hdf5.Datatype{Class: "float", Size: 8}, Shape: []uint64{uint64(tc.batch)}, Raw: bytes.Repeat([]byte{1}, tc.batch*8)},
				"/signal": {Type: hdf5.Datatype{Class: "float", Size: 4}, Shape: []uint64{uint64(tc.batch), uint64(tc.columns)}, Raw: bytes.Repeat([]byte{2}, tc.batch*tc.columns*4)},
			}
			for _, estimate := range []struct {
				name string
				n    uint64
			}{{"None", 0}, {"Exact", uint64(tc.rows)}, {"Large", 1 << 60}} {
				b.Run(estimate.name, func(b *testing.B) {
					path := filepath.Join(b.TempDir(), "recording.h5")
					in := hdf5.Inputs{Dimensions: map[string]uint64{"N": estimate.n}}
					var appendTime, flushTime time.Duration
					b.ReportAllocs()
					for b.Loop() {
						f, err := os.Create(path)
						checkBench(b, err)
						rec, err := s.Begin(f, in)
						checkBench(b, err)
						for range 4 {
							start := time.Now()
							for range tc.rows / tc.batch / 4 {
								if err := rec.Append(batch); err != nil {
									b.Fatal(err)
								}
							}
							appendTime += time.Since(start)
							start = time.Now()
							if err := rec.Flush(); err != nil {
								b.Fatal(err)
							}
							flushTime += time.Since(start)
						}
						checkBench(b, rec.Finish())
						checkBench(b, f.Close())
					}
					info, err := os.Stat(path)
					checkBench(b, err)
					b.ReportMetric(float64(info.Size()), "file-B")
					b.ReportMetric(float64(appendTime.Nanoseconds())/float64(b.N*(tc.rows/tc.batch)), "ns/append")
					b.ReportMetric(float64(flushTime.Nanoseconds())/float64(b.N*4), "ns/flush")
				})
			}
		})
	}
}
