# HDF5

A pure Go library for creating, reading and validating standard HDF5 files
using shared schemas. The first release targets three Tensoli applications:

| Application | First-release use |
| --- | --- |
| TIS — Tensoli Ion Spectrometry | Initialize measurement files, append scans and read measurements. |
| TUP — Tensoli UPLC Platform | Initialize instrument files, append samples and read recorded data. |
| TOM — Tensoli Object Manager | Inspect and preview files from both producers, validate them and read selected data. |

**Status:** Phase 7 streaming writer implemented. The local Go module `hdf5`
provides [internal metadata inspection](internal/format/metadata.go) over
`io.ReaderAt`. It reads the object graph, attributes, datatype and dataspace
descriptors, layouts and filter pipelines without decoding measurement
arrays. The [internal dataset reader](internal/format/read.go) supports
full and strided reads, typed numbers, strings, variable-length bytes,
compound field projection and bounded previews. The [schema engine](schema.md)
uses these readers for TOM-compatible validation. The [internal writer](internal/format/write.go)
creates files from explicit object trees or [schema settings](schema.md#creation).
The [recorder](schema.md#recording) checks coordinated append batches and
publishes readable snapshots on flush. Public API and application integration
are pending. See [reader limits](compatibility.md#dataset-reader).

See the [application requirements](requirements.md), [compatibility
study](compatibility.md) and [decision log](DECISIONS.md) for scope.

## Development

Use Go 1.27 or later. The binary reader uses only the standard library.
Validation uses [TOM's two schema dependencies](DECISIONS.md#2026-12-15--reuse-toms-validation-dependencies-accepted).

```sh
CGO_ENABLED=0 go test ./...
go vet ./...
go test ./internal/format -fuzz FuzzFields -fuzztime 10s
go test ./internal/format -fuzz FuzzInspect -fuzztime 10s
go test ./internal/format -fuzz FuzzScaleOffset -fuzztime 10s
go test ./internal/format -bench . -benchmem
```

Tests inspect all six [producer fixtures](testdata/README.md). With
`h5dump` and `h5repack` on `PATH`, they compare the original and repacked
hierarchies with the reference XML, including attribute names and types,
dataset dimensions, maximum extents and chunk shapes. They also compare
all 127 datasets and their repacked counterparts with `h5dump` binary
output, concatenating variable-length elements for comparison. `h5diff` checks
two copies with rewritten superblock versions and checksums and compares
all six originals with files recreated by the Go writer. The recording tests
also replay TIS profile raw data and TUP boundary scans across three flushes,
checking each published prefix with `h5dump` and final data with `h5diff`. Use
`go test -v ./...` to see skipped reference checks.

## Shared schemas

The validator implements TOM's existing JSON Schema Draft 2020-12 vocabulary for HDF5.
For each file format, the producer and TOM should use the same schema file.
The producer supplies runtime dimensions and measurements. The library
initializes the structure and checks writes. TOM checks the resulting file
against the same definition without duplicating it in application code.

Schemas should describe groups, datasets, attributes, concrete datatypes,
required and optional objects, units and constraints. Named dimensions
express relationships: for example, a time vector and an intensity matrix
can share a growing scan count while the matrix has a fixed channel count.
Creation settings supply defaults, initial sizes, chunking and compression.
A constraint that accepts several datatypes can validate existing files
but needs a concrete type before creation.

Basic inspection and typed reads should also work without a schema.
Metadata inspection and bounded previews should avoid loading entire
measurement arrays.

## Format and compatibility

Target modern HDF5 structures in pure Go, without cgo, libhdf5 or external
utilities at runtime. Choose the initial set of encodings from real TIS and
TUP files and the needs of all three applications. Support typed reads and
writes, partial reads, extendible datasets and coordinated appends.

The current producers use some older structures. `h5repack --latest` alone
retained most v1 chunk indexes in the fixture corpus. See the
[conversion results](compatibility.md#conversion-experiment) before repacking.
Broad legacy support, arbitrary file restructuring and schema inference
are outside the initial scope unless an application requires them.

## First-release acceptance

1. Read representative files produced by existing TIS and TUP writers.
   Compare structure, values and selected slices with independent HDF5 tools.
2. Exercise both applications with the Go library to initialize, append,
   close and reopen files. Confirm independent tools can read the results.
3. Exercise TOM against both producers' files using the shared schemas.
   Verify previews, selected reads, successful validation and useful errors
   for invalid files.

See [AGENTS.md](AGENTS.md) for verification and documentation requirements.
