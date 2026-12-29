# HDF5 performance

## Library benchmarks

Measured 2026-12-15 on Apple M3, darwin/arm64, Go 1.27.5, eight Go
processors, library `824cf71` (runtime code `b9878bb`). Median of three
runs of the [public API benchmarks](../tests/performance_test.go):

```sh
go test ./tests -run '^$' -bench . -benchmem -benchtime 500ms -count 3
```

The matrix contains 1,024 identical rows of 512 float64 values,
`sin(column/32)`, totaling 4 MiB. Compare fixed contiguous storage with
an unlimited first dimension, 128 × 512 chunks, shuffle and deflate 4.
Neither uses lossy scaling. MB/s counts logical bytes returned or supplied
per second in decimal units, not disk traffic.

| Operation | Contiguous | Filtered |
|---|---:|---:|
| Inspect metadata | 4.50 µs | 4.71 µs |
| Validate with compiled schema | 5.82 µs | 6.04 µs |
| Read all 4 MiB | 0.958 ms · 4,376 MB/s | 5.12 ms · 819 MB/s |
| Read rows 127–128 (8 KiB) | 2.03 µs · 4,040 MB/s | 1.26 ms · 6.49 MB/s |
| Create, sync, validate and close | 7.17 ms · 585 MB/s | 10.72 ms · 391 MB/s |
| Record 16 batches and close | — | 19.02 ms · 220 MB/s |
| File size after creation | 4,194,515 B | 52,802 B |
| File size after recording | — | 53,004 B |

Reads reuse an inspected file and return packed values without `Numbers`.
Repeated reads benefit from the OS cache. Validation includes inspection
and checks the required dataset, type and shape without reading the matrix.
Writes include opening a fresh or truncated file; input preparation and
schema compilation are outside timing. Recording starts empty with `Begin`,
appends 64 rows per call and ends with `Finish`, without intermediate
flushes. Contiguous datasets cannot grow.

The repeated signal compresses unusually well. The two-row read crosses
a boundary, so the filtered reader decodes two 512 KiB chunks to return
8 KiB. It allocated 3.80 MB per call versus 16.9 kB contiguous; full reads
allocated 19.37 MB versus 8.39 MB. These are cumulative Go allocations,
not peak memory. Choose chunk dimensions for the selections readers make.

`BenchmarkNetCDF` took **60.35 µs** and allocated 286,002 B per operation.
It inspects a [NetCDF-4 classic-model file](../testdata/netcdf/classic.cdl),
resolves `/sample` dimension scales and reads nine float32 values across
four filtered tiles. Generation with `ncgen -k nc7` is outside timing;
the benchmark skips if `ncgen` is unavailable. This small case measures
metadata and filter overhead, not sustained throughput.

## Recording capacity

The [capacity benchmark](../tests/capacity_benchmark_test.go) records a
float64 time vector and float32 matrix with four flushes. Graph runs use
36,000 × 3 values, 100-row batches and 256-row chunks. Scan runs use
4,096 × 1,024 values, 32-row batches and 64-row chunks.

```sh
go test ./tests -run '^$' -bench '^BenchmarkRecordingCapacity$' -benchmem -benchtime=5x -count=3
```

Median of three separate test processes per case, five recordings per
process, Apple M3, darwin/arm64, Go 1.27.5. Allocations and allocated
bytes are per recording. Peak RSS covers the process (`/usr/bin/time -l`).
Append and flush times are per call.

| Workload | Estimate | Allocations | Allocated B | Peak RSS MiB | Append µs | Flush ms | File B |
|---|---:|---:|---:|---:|---:|---:|---:|
| Graph | 0 | 15,112 | 944,696 | 13.77 | 9.50 | 6.02 | 749,000 |
| Graph | 36,000 | 15,096 | 927,096 | 13.92 | 6.89 | 5.74 | 749,000 |
| Graph | 2⁶⁰ | 15,095 | 931,427 | 13.78 | 6.96 | 5.82 | 749,000 |
| Scan | 0 | 5,956 | 813,923 | 13.98 | 21.82 | 9.27 | 16,817,846 |
| Scan | 4,096 | 5,944 | 810,899 | 14.16 | 22.32 | 9.65 | 16,817,846 |
| Scan | 2⁶⁰ | 5,944 | 820,096 | 13.84 | 22.37 | 9.52 | 16,817,846 |

Accurate estimates reduced allocations in both workloads. Timing varied
between runs. Reservation starts at the first complete band and covers
at most 256 chunk references (6 KiB) per stream. The index grows normally
as more chunks arrive. No measurement payload is reserved for future rows.

## Application measurements

These examples show streaming appends and bulk file creation in two
downstream applications using library `cc8b8f0` on darwin/arm64.
See the [historical integration checks](verification.md).

Single offline runs using identical synthetic input for each implementation.
Timings exclude compilation. RSS is the maximum for the whole test process
from `/usr/bin/time -l`, including setup. These are observations, not targets.

| Operation | Previous | Go |
| --- | ---: | ---: |
| TIS append 5,000 scans | 825 ms | 399 ms |
| TIS active read of last ten scans | 0.47 ms | 16.49 ms |
| TIS close after active read | 5.03 ms | 7.55 ms |
| TIS peak RSS | 34.6 MiB | 24.1 MiB |
| TIS output | 15.3 MiB | 12.0 MiB |
| TUP publish and verify 128 MiB PDA spool | 992 ms | 296 ms |
| TUP peak RSS | 169.1 MiB | 32.0 MiB |

TIS used a four-function method, one emitting continuum function,
512 uint16 samples and 1,356 raw bytes per scan. The Go active read
includes publishing a synced snapshot and inspecting its metadata.
Repeated dirty snapshots add metadata and padded tails to the file.
TUP used 32,768 rows of 512 float64 values with a repeated sine pattern.
Compression time and size depend on signal content.
