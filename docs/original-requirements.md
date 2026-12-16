# Original integration requirements

This historical brief records the initial use cases and integration goals
at the revisions in the [fixture inventory](../testdata/README.md).
For current requirements see the [release criteria](../README.md#release-criteria)
and [compatibility matrix](compatibility.md#support-matrix).

## NetCDF-4 interoperability

Target HDF5 storage used by both NetCDF-4 models. Read original files and
create logically equivalent files from caller-supplied definitions. Require:

- Object references, dimension scales and ordered links and attributes,
  including dense metadata and large attributes.
- Committed types, enums, opaque values, arrays, compounds and variable-length
  values in datasets and attributes, including nested members.
- Arbitrary chunk shapes, per-axis maximum extents, multiple unlimited axes,
  sparse storage and fill values, shuffle, deflate and Fletcher32.
- Bounded full and selected reads, independent verification of generated
  files and explicit errors for unsupported encodings and filters.

Track [observations](compatibility.md#netcdf-4) separately from these goals.
Classic CDF binary formats are distinct from the HDF5-based classic model.

## TIS

Sources: `server/record_hdf5.go`, `recording.go`, `recording_scan.go` and
`data_hdf5.go` in the TIS server.

- Create a run exclusively, persist effective method bytes, native records,
  scalar definitions, calibration and root attributes. Flush after setup
  and at start. Support updating outcome and duration and closing a
  configured, completed or incomplete file.
- Append raw variable-length byte records even when decoding fails. Allow
  numbered functions and streams to appear during recording. Keep raw
  indices independent of decoded row counts. Preserve late rows until
  the application finalizes the run.
- Support 256-row chunks with an unlimited leading extent, fixed-width
  intensity matrices, packed channel and window compounds, variable-length
  event text and independently growing vectors. Preserve exact uint64
  offsets and NaN fields. Centroid offsets have one more entry than scans.
- Read active recordings under application synchronization as well as
  closed files. Support retention-time lookups, row windows, projected
  compound fields and indexed slices into flattened samples. Test bounded
  memory on long runs and visibility after append. In-process reads do not
  establish a requirement for cross-process SWMR.

Check SIR, MRM and continuum fixtures first. Add centroid offsets, compound
windows, uint16 profiles and longer multi-function recordings before
claiming full stream coverage.

## TUP

Sources: `docs/timeseries.md`, `server/run_hdf5*.go`, `run_graph.go`,
`run_pda.go` and `run_snapshot.go` in TUP.

- Preserve the existing lifecycle: TUP spools samples and serves snapshots
  during acquisition. It writes committed prefixes to a temporary HDF5
  file at finalization, syncs, closes, verifies and publishes exclusively.
  Failure must leave the spool available. Support application-owned files
  without requiring an unrestricted pathname.
- Write version, submission, run and method attributes. Omit empty signals.
  Graphs are float32 vectors under device groups with per-series rates,
  descriptions and optional units. Preserve exact UTF-8 byte widths.
- PDA scans are float64 matrices with 1–512 columns. Preserve the optional
  float32 wavelength vector and pixel bounds. Each configured trace is a
  separate float64 vector with its own count and rate. Do not impose a
  global row dimension. Support strided reads and bounded row streaming.
- Decode the [PDA filter pipeline](compatibility.md). Existing writes use
  seven-decimal scale-offset. TUP v1 also permits lossless storage; changing
  write policy needs review. Compare decoded data rather than idealized
  pre-quantization inputs.

Check graph, paired PDA and boundary fixtures. Exercise the existing
independent timing and failed-publication tests at integration. Benchmark
full-width scans and finalization memory with long spools.

## TOM

Sources: TOM's `hdf5.md`, `internal/hdf5`, `store/hdf5_test.go` and
`cli/show_test.go`. TOM already implements validation. Extract its semantics
instead of inferring the contract from its CLI preview.

- `representations.hdf5` uses JSON Schema Draft 2020-12. An empty mapping
  still requires a readable file. Nonempty schemas validate from the root
  using `kind`, `dtype`, `shape`, `attributes` and `dimensions`. Keep
  attributes separate from identically named children.
- Preserve null, scalar and zero-length dataspaces, wildcards, signed
  dimension offsets, group-local bindings, inherited declarations and
  shadowing. Numbered groups may have different sizes.
- Validate scalars by value and arrays by metadata, including first-extent
  limits. Preserve rejection of schema references and array element
  constraints. Match compound members by name independent of padding or
  order; support nested types, string length and charset, enum members
  and array datatypes distinct from dataspace dimensions.
- Resolve local hard and soft links per path without unbounded recursion.
  Cycles, missing and external links cannot satisfy required objects.
  Do not fetch external or virtual payloads. Preserve the validator's
  traversal budget and path diagnostics including `/@attribute`. TOM
  selects the bound type revision and retains the original bytes.
- Keep bounded previews separate. TOM shows small values inline, describes
  arrays over ten elements and escapes leading underscores. Preserve CLI
  and MCP behavior. Test TOM's schema and preview fixtures as well as
  producer files; its fixtures include links, cycles and big-endian data.

The [schema engine](schema.md) reuses TOM's compiler and vocabulary.
Neither a broad numeric constraint nor a pattern for
numbered groups selects a concrete storage type or group count. Review
creation parameters and storage settings separately from validation.

## Verification baseline

Existing application tests passed offline for the [captured cases](../testdata/README.md),
TUP independent channel timing, spool retention and viewer archives, and
TOM's HDF5 store and CLI tests. TOM's example schema accepted `tis-sir.hd5`
via `TOM_TEST_HDF5_RUN`. Temporary tests exercised TOM's existing open,
metadata traversal and preview paths (budgets 0 and 512) on all six files.
This did not validate all six against application-specific shared schemas.

See the [integration results](verification.md) and [performance measurements](performance.md).
The small offline fixtures establish correctness cases, not throughput
targets or power-loss guarantees.
