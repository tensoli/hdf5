# HDF5

A pure Go library and [command-line tool](#command-line) for reading,
writing and validating HDF5 files. No cgo, no libhdf5, no external runtime
dependencies.

- Read and write HDF5 files using native Go.
- Inspect metadata and read selected data without loading entire datasets.
- Record growing datasets with coordinated appends and readable snapshots.
- Define, create and validate files using **[HDF5 Schema](#hdf5-schema)**.
- Explore files interactively from the terminal.

## HDF5 Schema

HDF5 provides a flexible way to store scientific data, but it does not
prescribe how applications should organize their files. Two valid HDF5
files can have entirely incompatible structures.

This library extends **JSON Schema Draft 2020-12** with a declarative
vocabulary for HDF5 datatypes, dataspaces, attributes and named dimensions.
Independent applications can share a single YAML or JSON schema as:

- **Documentation** — describe the structure and meaning of a file.
- **Creation template** — initialize groups, datasets, attributes and storage settings.
- **Recording contract** — enforce relationships between growing datasets.
- **Validation contract** — check existing files against expected structures and constraints.

### Example

Consider a measurement with timestamps and three signal channels. Every
timestamp must correspond to exactly one row of measurements. Save this
definition as `schema.yaml`:

```yaml
kind: group
dimensions:
  N: {minimum: 0}

required: [time, signal]

properties:
  time:
    dtype: float64
    shape: [N]
    storage:
      chunks: [256]
      unlimited: [N]

  signal:
    dtype: float32
    shape: [N, 3]
    storage:
      chunks: [256, 3]
      unlimited: [N]
      deflate: 4
```

The shared dimension `N` ties the length of `/time` to the row count of
`/signal`. You don't need to know the final length in advance. During
recording, the library rejects a batch that would leave the counts unequal.

Create an empty file and validate it against the same schema:

```sh
hdf5 create schema.yaml run.h5 --dim N=0
hdf5 validate run.h5 schema.yaml
```

To start from an existing file, extract its observed structure:

```sh
hdf5 schema run.h5 > observed.yaml
```

Extraction does not assume that equal lengths imply a shared dimension.
You can also compile the same schema directly through the [Go API](#go-api).

### Logical structure and physical storage

HDF5 Schema separates what a file **must contain** from how its data
**should be stored**. The example requires a three-column `float32` matrix
aligned with the timestamp vector. Chunk sizes and compression guide file
creation, but a file with a different storage layout can still pass validation.

### Schema capabilities

| Feature | Description |
|---|---|
| Groups and datasets | Required, optional and dynamically named objects |
| Datatypes | Numeric, string, compound, enum, array, opaque and variable-length types |
| Attributes | Metadata types, shapes and scalar constraints |
| Named dimensions | Shared extents and relationships between datasets |
| Dimension scales | Coordinate associations and axis labels |
| Constraints | Constants, enumerations, ranges, patterns and conditional rules |
| Storage | Chunking, compression, checksums, fill values and unlimited dimensions |
| Validation | Object-path diagnostics and metadata-based array validation |

Schemas are optional. Inspection and reading work without them.
See the [schema reference](docs/schema.md) and
[machine-readable meta-schema](docs/schema.json).

## Installation

Use Go 1.27 or later. Add the library to your application module:

```sh
go get github.com/tensoli/hdf5
```

Install the command-line tool:

```sh
go install github.com/tensoli/hdf5/cmd/hdf5@latest
```

## Command line

From a checkout, build with `go build ./cmd/hdf5` or install with `go install ./cmd/hdf5`.
See the [CLI reference](docs/cli.md).
The executable needs no external HDF5 tools. Cobra, YAML, readline and
shellwords are CLI-only.

```sh
hdf5 shell testdata/tup-boundary.hd5 --cd /pda
hdf5 axes testdata/tup-pda.hd5 /pda/scan
hdf5 tree testdata/tup-pda.hd5 --attributes
hdf5 dump testdata/tis-mrm.hd5
hdf5 read testdata/tup-pda.hd5 /pda/scan --slice '0:2,:'
hdf5 table testdata/tis-mrm.hd5 /ms/function/1/channels/definition --types
hdf5 plot testdata/tup-boundary.hd5 /pda/channel_1
hdf5 plot testdata/tis-profile.hd5 /ms/function/1/continuum
hdf5 schema testdata/tis-mrm.hd5 > schema.yaml
hdf5 check schema.yaml --creation
hdf5 validate testdata/tis-mrm.hd5 schema.yaml
```

The read-only [`shell`](docs/cli.md#interactive-shell) keeps a file open
while you navigate with `cd`, `ls`, `lw` and `la`. Use relative paths,
Tab completion and session history. `reload` refreshes the snapshot.

[`axes`](docs/cli.md#dataset-axes) lists dimensions and attached HDF5
coordinate scales, including units, range and spacing. Dataset `info`
includes the same summaries.

[`table`](docs/cli.md#terminal-tables) displays records, vectors, matrices
and groups of equal-length vectors with original row indices. Use `--field`
to choose columns, `--slice` to select rows and `--all` to expand the preview.

[`plot`](docs/cli.md#terminal-plots) renders numeric vectors as terminal
charts and matrices as heatmaps. It recognizes PDA wavelengths and packed
continuum scans, preserves peaks by default and uses color automatically.

## Go API

Import `"github.com/tensoli/hdf5"` and use the `hdf5` package:

```go
src := hdf5.Source{Reader: f, Size: uint64(info.Size()), Limit: 8 << 20}
r, err := hdf5.Inspect(src, 8 << 20)
if err != nil { return err }
sel := hdf5.Selection{Start: []uint64{127, 0}, Count: []uint64{2, 2}}
v, err := r.Read("/pda/scan", &sel, 8 << 20)
if err != nil { return err }
samples, err := hdf5.Numbers[float64](v)
```

`f` is an `io.ReaderAt`; `info` is its file info. Keep the input stable
and inspect again after a flush. `Limit` bounds individual blocks and
results; method budgets bound cumulative reads in bytes. A `Read` loads
each selected chunk at most once, including for strided selections. Use `Lookup`
for metadata, `Preview` for small values and `Values.Field` or
`Values.Strings` for compound or string data. See the [runnable example](hdf5_test.go).

`ReadAttribute(path, name, budget)` returns the same `*Values` as `Read`.
Use the object's path and a local attribute name. For example, with the
[sequence fixture](testdata/README.md#variable-length-sequences):

```go
v, err := r.ReadAttribute("/events", "example", 1 << 20)
if err != nil { return err }
first, err := hdf5.Numbers[int32](&v.Sequences[0]) // [7 -8 9]
```

`r.ResolveReference(v, i)` returns the target `*Object` for the zero-based
reference slot in a selection or attribute, or `(nil, nil)` for a null
reference. For a variable-length element pass `&v.Sequences[j]`.
Inspection charges retained hard-link paths to its byte budget.
Use keyed `Values` literals: `Sequences` and `References` require migrating
positional literals. See [object references](docs/schema.md#object-references)
and [sequence representation](docs/schema.md#variable-length-sequences).

`r.DimensionScales(path, budget)` returns `*hdf5.DimensionScales` with
`IsScale`, `Name` and one `Axis` per dimension. `Axis.Label` is the axis
label and `Axis.Scales` lists attached dataset paths in order. The reader
checks reciprocal references without loading coordinate arrays.
Use [`scale` and `axes`](docs/schema.md#dimension-scales) for creation,
recording and validation. Recordings can share fixed and growing scales
across datasets and preserve labels and attachment order at each flush.

`hdf5.Compile(doc)` accepts a parsed [schema](docs/schema.md). Use `Validate`
on a source, or `Create` and `Begin` on an empty caller-owned `*os.File`
with `hdf5.Inputs{Dimensions: ..., Values: ...}`. For [recording](docs/schema.md#recording)
use `Define` for late groups, `Append` for rows, `SetAttributes` for
metadata changes, then `Flush` or `Finish`. Close the file in the application.
With the [example schema](#example), supply an estimate for a new recording:

```go
rec, err := schema.Begin(f, hdf5.Inputs{
    Dimensions: map[string]uint64{"N": 36000},
})
```

Without initial data, `/time` starts at `[0]` and `/signal` at `[0, 3]`.
`Begin` and `Define` now treat the leading unlimited dimension of an empty
stream as a [row estimate](docs/schema.md#recording). To start with readable
fill rows, supply them explicitly. `Create` still uses the requested extent.

Use keyed `Inputs` literals. For fixed datasets, [row sources](docs/schema.md#row-sources)
stream committed data directly from open files.
`Create` also supports hard, soft and external links through
[`Inputs.Links`](docs/schema.md#creation), including hard links to ancestors.

### Archiving completed recordings

After `Finish`, close the file and keep exclusive access during optimization.
Choose one of these calls:

```go
err := hdf5.Optimize("run.h5")
```

```go
err := hdf5.OptimizeTo("run.h5", "archive/run.h5")
```

`Optimize` atomically replaces the source. `OptimizeTo` leaves the source
intact and creates a separate archive in an existing directory. The destination
may be on another filesystem. `errors.Is(err, os.ErrExist)` reports an
occupied destination, including one created during optimization.

Both calls rebuild the final snapshot and verify the metadata and decoded
values before publication. If an eligible original is already as small or
smaller, `Optimize` retains it and `OptimizeTo` copies it. A `nil` result
means the archive is ready. `errors.Is(err, hdf5.ErrDurability)` means the
verified archive is visible but syncing its directory failed.

See [archive layouts and filesystem requirements](docs/compatibility.md#archive-optimization).

## Supported HDF5 features

**Metadata and values.** The [metadata reader](internal/format/metadata.go)
inspects the object graph, attributes, datatypes, dataspaces, layouts and
filter pipelines without decoding dataset payloads. It handles compact and
dense links and attributes, including [indirect heaps and multilevel name
indexes](docs/compatibility.md#metadata-reader). The [dataset reader](internal/format/read.go)
supports full and strided reads, typed numbers, strings, variable-length
sequences, compound field projection and bounded previews.

**Creation and ordering.** The [writer](internal/format/write.go) switches
links and attributes independently to dense storage on the ninth entry
or when an entry exceeds the compact message size limit. `Object.LinkOrder`
and `Object.AttributeOrder` list local names in creation order, or `nil`
when untracked. Set the corresponding [input maps](docs/schema.md#creation-order)
to preserve order when writing.

**Datatypes.** `Object.Datatype` identifies a [named datatype](docs/schema.md#committed-datatypes).
`Datatype.Committed` gives its absolute path on the definition and on
datasets and attributes that share it. Inline types have an empty path.
For [opaque values](docs/schema.md#opaque-values), `Datatype.Size` is the
byte width, `Datatype.Tag` holds the tag and `Values.Raw` contains packed bytes.

**Sparse storage.** Uninitialized arrays use [sparse storage](docs/schema.md#sparse-storage).
Explicit empty fills use `storage.fill: ""` for variable strings and
`storage.fill: []` for variable-length sequences. Reads return the fill
value for unallocated regions, including strided selections across chunks.

**Chunks and recording.** `storage.chunks` can [tile any axis](docs/schema.md#multidimensional-chunks).
[`storage.unlimited`](docs/schema.md#unlimited-dimensions) accepts one or
more named axes. Appends grow only the leading axis. The [recorder](docs/schema.md#recording)
checks coordinated batches and publishes readable snapshots on flush.
The writer selects [chunk indexes](docs/compatibility.md#file-writer)
automatically and uses the minimum common byte width for chunk dimensions
and element size, as required by HDF5 2.0.0.

**Filters.** Chunked `float64` data supports decimal scale-offset (0–15
places) before shuffle and deflate. Set `storage.fletcher32: true` to
checksum each stored chunk. Reads verify selected chunks automatically.

## Compatibility and limitations

The library writes modern HDF5 structures and reads a documented
[subset of HDF5](docs/compatibility.md#support-matrix). Broad legacy
support and arbitrary file restructuring are outside the supported profile.
`h5repack --latest` alone retained most v1 chunk indexes in the fixture
corpus. See the [conversion results](docs/compatibility.md#conversion-experiment)
before repacking.

[NetCDF-4 compatibility](docs/compatibility.md#netcdf-4) is **partial**.
Applications supply the conventions. The [reference tests](testdata/README.md#netcdf-4)
exercise the ordinary HDF5 reader; there is no NetCDF runtime dependency.

## Performance

Selected reads follow fixed and extensible array pages and V2 chunk B-trees
on demand. See [reader limits](docs/compatibility.md#dataset-reader) and
[benchmarks](docs/performance.md) for timings and memory usage.

## Development

Run commands from the module root. `tests/` exercises the public API;
the root test file supplies the runnable package example.

Use Go 1.27 or later. The binary reader uses only the standard library.
The schema engine uses `jsonschema/v6` and `golang.org/x/text` for
Draft 2020-12 validation and diagnostics.

```sh
go test ./...
go vet ./...
go test ./internal/format -fuzz FuzzFields -fuzztime 10s
go test ./internal/format -fuzz FuzzInspect -fuzztime 10s
go test ./internal/format -fuzz FuzzScaleOffset -fuzztime 10s
go test ./internal/format -bench . -benchmem
go test ./tests -run '^$' -bench . -benchmem
```

Tests inspect all six [producer fixtures](testdata/README.md). With
`h5dump` and `h5repack` on `PATH`, they compare the original and repacked
hierarchies with the reference XML, including attribute names and types,
dataset dimensions, maximum extents and chunk shapes. They also compare
all 127 datasets and their repacked counterparts with `h5dump` binary
output, concatenating variable-length elements for comparison. `h5diff` checks
two copies with rewritten superblock versions and checksums and compares
all six originals with files recreated by the Go writer. The recording tests
also replay variable-length records and chunked matrices across three flushes,
checking each published prefix with `h5dump` and final data with `h5diff`. Use
`go test -v ./...` to see skipped reference checks. The [NetCDF-4
corpus](docs/compatibility.md#netcdf-4) also checks both models with `ncgen`,
`ncdump` and HDF5 tools, including complete logical comparisons after
rewriting all ten files.

## Continuous integration

Pushes to branches and `v*` tags, and pull requests, run two workflows:

- [CI](.github/workflows/ci.yml) builds and tests on Linux, macOS and
  Windows. Linux also checks formatting, dependencies, vet and races.
- [Compatibility](.github/workflows/compatibility.yml) runs the complete
  suite on Linux with HDF5 1.14.6, 2.0.0 and 2.3.0 and NetCDF-C 4.10.1.
  Skipped tests fail these jobs. The 2.3.0 job publishes Go coverage.
  A separate Node.js job opens the original datasets with h5wasm and
  compares every value of a Go-written chunked matrix.

[Nightly](.github/workflows/nightly.yml) runs at 03:23 UTC or on manual
dispatch. It fuzzes each target for five minutes, repeats the suite in
shuffled order and publishes benchmark results without timing thresholds.
[Dependabot](.github/dependabot.yml) groups GitHub Actions updates weekly.

## Release criteria

Tag the exact commit that passed CI and Compatibility on `main`. Verify
both workflows again on the version tag.

1. Run the Go tests and vet. Check the public API and CLI against the
   documented behavior, including malformed inputs and bounded reads.
2. Compare metadata, values and cross-chunk selections with independent
   readers. Check original and repacked fixtures, both NetCDF-4 models
   and Go-created files. Account for skipped checks.
3. Reopen snapshots after multiple appends. Verify that rejected batches
   leave streams unchanged and that schema errors identify the failing path.
4. Compare representative benchmarks and allocation counts with previous
   measurements and investigate regressions.

See [AGENTS.md](AGENTS.md) for verification and documentation requirements
and [DECISIONS.md](DECISIONS.md) for design decisions.

## Origins

The library grew out of work on three Tensoli applications: TIS (Tensoli
Ion Spectrometry), TUP (Tensoli UPLC Platform) and TOM (Tensoli Object
Manager). The idea of describing HDF5 files with a JSON Schema vocabulary
originated in TOM. The library extended that idea to use one definition
for validation, file creation and recording.

The [original integration results](docs/verification.md) document those
early uses. The library and its tests run independently of all three applications.

## License

[MIT License](LICENSE) — Copyright (c) 2026 Tensoli GmbH.
