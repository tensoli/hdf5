# HDF5 decisions

## 2026-12-29 — Capacity estimates for empty streams (accepted)

Use the leading unlimited dimension as a row estimate in both `Begin`
and `Define` when initial values are absent. This lets scheduled runs
finish early or exceed their estimate without exposing unwritten rows.
Keep actual extents for explicit data and `Create`. Callers needing an
initial fill prefix must now supply it. [Measurements](docs/performance.md#recording-capacity)
support a bounded reservation of chunk references on the first complete
band, avoiding allocations for streams that remain empty.

## 2026-12-29 — Archive completed recordings (accepted)

Use separate [Optimize and OptimizeTo](README.md#archiving-completed-recordings)
functions so each operation has a fixed argument count and explicit
replacement behavior. Stage in the destination directory, reopen and verify
before publication, and expose `ErrDurability` for directory sync failures
after publication. A separate destination protects the acquisition copy
through upload and can reside on another filesystem.

Rebuild only reachable objects and fix eligible extents. Choose standard
lossless filters adaptively and checksum newly compressed chunks. Keep
variable-length records in their original representation to preserve the
schema. Retain or copy an eligible original when a rebuild saves no space.

## 2026-12-17 — Read selections in chunk order (accepted)

Load each intersecting chunk once and scatter selected values into row-major
output. This avoids repeated decompression across rows without raising the
read budget or retaining multiple decoded chunks.

## 2026-12-16 — Sparse fills and non-finite values (accepted)

Keep sparse string fills rather than allocating missing chunks to work
around older native readers. Verify the limitation with a native-written
[control](docs/compatibility.md) before testing a writable memory image.

Use distinct [JSON strings](docs/cli.md) for NaN and signed infinities.
Unlike `null`, these preserve which value occurred without changing finite
numbers or the binary data.

## 2026-12-16 — Cross-platform CI and Linux reference checks (accepted)

Test Go on Linux, macOS and Windows. Concentrate native HDF5, NetCDF and
WebAssembly verification on Linux to avoid rebuilding the tool matrix on
every OS. Include HDF5 2.0.0 because it rejects nonminimal chunk dimension
widths accepted by 2.3.0. Require [CI and Compatibility](README.md#continuous-integration)
before tagging the tested commit. Keep longer fuzz runs, shuffled tests
and benchmark measurements in a separate nightly workflow.
Track major action versions rather than development branches. Group
weekly Dependabot updates for review and pin reference tool versions
to keep interoperability results comparable.

## 2026-12-16 — Standalone library and CLI (accepted)

Use [library release criteria](README.md#release-criteria) instead of
requiring builds of three downstream applications. This makes verification
reproducible from a checkout and defines compatibility by HDF5 features.
Keep the original files as independent test inputs and credit TOM for the
schema concept. Downstream projects own their integration checks.

## 2026-12-16 — Dataset axes (accepted)

Share the [axis summaries](docs/cli.md#dataset-axes) between `axes` and
dataset `info`. Use explicit HDF5 dimension scales so equal lengths alone
do not imply an association. Compute ranges and spacing from coordinate
values in bounded reads, leaving the measurement array untouched.

## 2026-12-16 — Read-only HDF5 shell (accepted)

Reuse the CLI commands against one open snapshot per session, with fresh
flags per line. Use `ls`, `lw` and `la` for the three listing modes.
Follow TOM's shell conventions with `ergochat/readline` for editing and
completion and `mattn/go-shellwords` for quoting, rather than implementing
terminal editing or invoking an OS shell. Keep history in memory only.
See the [shell reference](docs/cli.md#interactive-shell).

## 2026-12-16 — Terminal tables (accepted)

Use a dedicated [`table`](docs/cli.md#terminal-tables) command for human
inspection. Reuse `read` selection syntax and preserve source indices so a
preview can guide a subsequent read. Fit rows and columns to the terminal
without interpreting application-specific sentinel values.

## 2026-12-15 — Terminal plots (accepted)

Render [numeric plots](docs/cli.md#terminal-plots) in the standalone CLI
using bounded selections. Preserve narrow peaks with maximum aggregation
by default. Use one fixed Inferno gradient with automatic color detection
instead of a palette selector. Keep instrument display conventions out of
the HDF5 reader.

## 2026-12-15 — Schema-driven CLI creation (accepted)

Resolve patterns, scoped dimensions and wildcard extents before running
the existing planner. Keep creation inputs independent of the validation
schema. Use the same plan for preview and writing; check the staged
file against the original schema. This avoids per-producer CLI logic
and preserves existing Go callers. See [creation](docs/cli.md#creation).

## 2026-12-15 — Standalone CLI (accepted)

Ship one `hdf5` command in this module. Keep binary operations in the Go
library, not native tools or application-specific commands. Use Cobra for
subcommands and YAML for structured documents only in the CLI. Preserve
the compact dump convention; use `@` in paths and tree output. See the
[command reference](docs/cli.md).

## 2026-12-15 — Explicit empty variable-length fills (accepted)

Accept `storage.fill: ""` for variable strings and `storage.fill: []` for
sequences. Preserve the distinction between a default fill and an explicit
empty value when writing sparse data and recording partial chunks.
See [sparse storage](docs/schema.md#sparse-storage).

## 2026-12-15 — Optional Fletcher32 writing (accepted)

Use `storage.fletcher32: true` for chunked creation and recording. Apply
the checksum last so readers can verify stored bytes before decoding.
Leave it off by default to preserve existing pipelines.

## 2026-12-15 — Opaque types and implicit ordering (accepted)

Expose opaque byte width and tag. Keep schema-generated compound layout
and enum ordering implicit: deterministic name order requires no extra
offset or ordering settings. See [opaque values](docs/schema.md#opaque-values).

## 2026-12-15 — Committed datatypes (accepted)

Expose named objects through `Object.Datatype` and retain the resolved
structure plus `Datatype.Committed` on uses. Support explicit identity
constraints for datasets and attributes because equal inline copies do
not share an object. Reuse hard-link traversal and address reservation.
See [schema](docs/schema.md#committed-datatypes).

## 2026-12-15 — Multiple unlimited schema dimensions (accepted)

Extend `storage.unlimited` to select multiple named axes in any order.
Unlisted maxima equal initial extents. Keep the row-based `Append`
contract and separate validation of current dimensions from storage.
See [schema examples](docs/schema.md#unlimited-dimensions).

## 2026-12-15 — Automatic chunk indexes (accepted)

Select the index from the tile grid and unlimited axes. Support paging,
indirect blocks and V2 chunk trees for reading and writing instead of
retaining direct-block writer limits. Keep physical index choices out
of schemas. Read only the required array pages or tree branches. See
[writer limits](docs/compatibility.md#file-writer).

## 2026-12-15 — Multidimensional tiles (accepted)

Allow `storage.chunks` to tile every axis for creation and recording,
rather than restricting recording to full-width chunks. Keep row-major
inputs and leading-axis appends. Retain one incomplete band per stream
so snapshots can pad edges without committing incomplete tiles. See
[limits and examples](docs/schema.md#multidimensional-chunks).

## 2026-12-15 — Automatic sparse storage (accepted)

Use the existing `storage.fill` and HDF5 default fill instead of adding
a sparse switch. Preserve the logical shape and omit fill-only chunks
before filtering. Compare packed bytes to preserve signed zeros and NaN
payloads. Read missing regions from physical fill metadata independently
of application attributes. See [sparse storage](docs/schema.md#sparse-storage).

## 2026-12-15 — Explicit creation order (accepted)

Use optional `LinkOrder` and `AttributeOrder` maps in `Inputs` and local
name slices on `Object`. Maps alone lose insertion order, and always
sorting names cannot reproduce producer order. Preserve untracked behavior
by default. Positional literals must switch to keyed fields. See
[creation order](docs/schema.md#creation-order).

## 2026-12-15 — Automatic dense metadata (accepted)

Share fractal heaps and V2 B-trees for links and attributes. Keep up to
eight entries compact where they fit, switch to dense storage on the ninth
or when a message cannot fit, and store dense objects above 4 KiB as huge
objects. This follows ordinary HDF5 storage choices without adding schema
settings or forcing callers to predict encoded sizes.

## 2026-12-15 — Generic HDF5 dimension scales (accepted)

Expose `Reader.DimensionScales` and [schema `scale` and `axes`](docs/schema.md#dimension-scales)
instead of requiring callers to construct both sides of HDF5 scale
associations. Validate labels and references by object identity. Keep
dimension length constraints in `shape` and application conventions in
callers. Creation uses `Create` because the associations store references.

## 2026-12-15 — Logical object references (accepted)

Use `Values.References` with absolute target paths and an empty string for
null. `Reader.ResolveReference` returns the existing object identity. Raw
addresses would couple callers to a particular file layout and prevent
portable creation. Reserve target headers before encoding data so even
compressed forward references and cycles work. See [scope and examples](docs/schema.md#object-references).

## 2026-12-15 — Typed variable-length sequences (accepted)

Use `Values.Sequences []Values` instead of untyped blobs to retain child
types, extents and nesting. Keep `Variable` for strings and byte sequences.
Positional `Values` literals must switch to keyed fields. Resolve typed
attributes with `Reader.ReadAttribute(path, name, budget)` rather than
expanding them during inspection. This shares the dataset representation
and bounds heap work separately. See [examples](docs/schema.md#variable-length-sequences).

## 2026-12-15 — NetCDF-4 interoperability (accepted)

Use both NetCDF-4 classic model and enhanced model files as independent
read and creation targets alongside TIS, TUP and TOM. Implement generic
HDF5 features, including dimension scales, rather than a NetCDF API or
schema dialect. Callers supply application metadata. This keeps the runtime
pure Go and makes the same storage capabilities available to other users.
Use NetCDF tools only for verification. Track [coverage](docs/compatibility.md#netcdf-4)
by encoding and distinguish reading from creation.

## 2026-12-15 — Create linked files in Go (accepted)

`Inputs.Links` names hard, soft and external links for `Create`. This
keeps creation separate from validation and allows TOM to generate real
cycles and aliases without a C generator. Use keyed literals; positional
`Inputs` callers must add the field. Keep the original TOM acceptance
files here as independent reader references. Recording plans remain trees.

## 2026-12-15 — Dynamic recording (accepted)

Support schema-checked `Define`, `SetAttributes` and null dataset creation.
TIS can discover streams late and finalize metadata without predeclaring
all possible streams or rewriting the recording at close. New groups
remain subject to their own schema and the recording schema.

## 2026-12-15 — Prioritize the three applications (superseded)

Superseded by [Standalone library and CLI](#2026-12-16--standalone-library-and-cli-accepted).

Build a pure Go reader, writer and verifier with no runtime libhdf5 or cgo.
Start with TIS, TUP and TOM instead of comprehensive historical HDF5
coverage. Standard-tool interoperability and exercising all three applications
are release requirements. This trades broad compatibility for a smaller
initial implementation. The exact [reader profile](docs/compatibility.md) is
still under review.

## 2026-12-15 — Reuse TOM's schema work (accepted)

Use TOM's completed HDF5 vocabulary and tests as the validation baseline
instead of introducing another schema language. Producers and TOM should
share schema files. Extract the reusable validation logic, keeping TOM's
type revisions and diagnostics at the application boundary. Validation
does not uniquely specify file creation; review any additions separately.
See the [original requirements](docs/original-requirements.md#tom).

## 2026-12-15 — Reuse TOM's validation dependencies (accepted)

Use `github.com/santhosh-tekuri/jsonschema/v6` v6.0.2 for Draft 2020-12
and `golang.org/x/text` v0.14.0 for its diagnostic interface. Keeping
compilation only in TOM would prevent independent validation by producers.
Isolate both imports in `internal/schema`. Accept already parsed documents
so the library does not depend on a YAML parser. The binary reader remains
standard-library-only.

## 2026-12-15 — Shared creation settings (accepted)

Use an optional [storage mapping](docs/schema.md#creation) rather than requiring
producers to repeat layout choices in Go. Keep `default` for initialization
and `fill` for storage. Validation remains independent of physical layout.
Write modern HDF5 structures and accept the older encodings required by
the original producer files.

## 2026-12-15 — Bind metadata to a source (accepted)

Expose a single `hdf5` package with a [snapshot reader](README.md#go-api).
Keeping the source with inspected metadata prevents callers from accidentally
supplying a different file to each read. Applications retain handle ownership
and inspect again after a flush.

## 2026-12-15 — Preserve TUP decimal storage (accepted)

Implement `storage.scale_offset` for 0–15 decimal places on chunked
float64 datasets. Keep TUP's existing precision of seven rather than
changing recorded digits and storage costs. Omit the setting for lossless
writes. Applications call the Go library directly; unsupported encodings
return errors rather than falling back to a native implementation.

## 2026-12-15 — Fixed row sources (accepted)

Supply [row sources](docs/schema.md#row-sources) for packed or interleaved files.
This avoids mapping the whole spool or copying every channel into memory.
Existing keyed `Inputs` literals still work; use keyed fields in place of
positional literals.

## 2026-12-15 — Modernize synthetic test fixtures (accepted)

Use HDF5 tools to migrate outdated application test data instead of
expanding legacy support solely to run tests. Verify logical equivalence
and inspect actual object headers and indexes after repacking. Preserve
the independent producer-output corpus for compatibility checks.
