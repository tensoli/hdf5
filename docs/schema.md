# HDF5 schema reference

An HDF5 schema describes a file's root group, its children and their
attributes using JSON Schema Draft 2020-12 and HDF5-specific keywords.
Pass the parsed schema mapping directly to `hdf5.Compile`. The resulting
schema can validate an existing file or, with concrete types and sizes,
[create a new one](#creation). Validation is read-only and offline.

## Checking a definition

Validate the definition itself against [schema.json](schema.json) with a
Draft 2020-12 validator supporting dynamic references. Supply the schema
mapping without an application-specific wrapper. For YAML, resolve aliases and
convert to JSON-compatible values first. Associate the meta-schema in the
editor rather than setting `$schema` to its filename: the only supported
`$schema` value in a definition is `https://json-schema.org/draft/2020-12/schema`.

For example, `{"properties":{"x":{"dtype":"float32","shape":["N"]}}}`
is valid. Changing `dtype` to `float128` fails at the nested definition.
The meta-schema applies the standard draft recursively, including under
`attributes` and `dimensions`. As in JSON Schema, unknown annotations
are allowed; datatype, axis and storage options are closed sets.

Always call `Compile` as well. It checks relationships such as equal chunk
and dataset rank, membership of unlimited names, integer syntax and byte
limits. Creation additionally resolves names, shapes, values, fill types and
link targets. A valid constraint need not describe a file that can be created.
`Schema.Validate` checks an HDF5 source, not the definition.

## Validation

An empty mapping checks the superblock and root group. A nonempty mapping
validates the root using JSON Schema Draft 2020-12 with format assertions.
Groups expose child names through `properties` and `patternProperties`.
Use `required` for mandatory children. The HDF5 validation keywords are:

| Keyword | Meaning |
| --- | --- |
| `kind` | `group`, `dataset`, `datatype` or `attribute` |
| `dtype` | Physical type, independent of JSON `type`. Supports numeric classes and widths, string length and charset, nested compound fields, enums, arrays and variable-length elements. |
| `shape` | `null` for null space, `[]` for scalar, `[0]` for empty vector. Axes can be fixed, `"*"`, named or offset, e.g. `"N+1"`. |
| `dimensions` | Numeric constraints on named extents. Declared names are inherited until shadowed; implicit names are local to the containing group. |
| `attributes` | Separate schema over native attributes on groups, datasets or named types. |
| `scale` | Mark a dataset as a dimension scale and specify its name. |
| `axes` | Ordered axis labels and attached scale paths, one mapping per dimension. |
| `storage` | [Dataset creation settings](#creation); physical layout is not a validation constraint. |
| `default` | Initial literal for creation, not an equality test. Use `const` to constrain a scalar. |

Numerical and string scalars support value constraints. Arrays use metadata
only: `minItems` and `maxItems` check the first extent. Array element checks,
literal array constants and schema references are rejected. Local links
are evaluated at each path; dangling, cyclic and external links cannot
satisfy required names. Errors identify paths such as `/1/intensity/@units`.

The [format limits](compatibility.md#metadata-reader) apply. Validation
limits metadata reads to 64 MiB, path depth to 128, projected objects and
attributes to one million, and scalar dataset strings to 1 MiB. It does not
decode arbitrary array elements or verify payload integrity.

`properties` does not imply `required`. Use `additionalProperties: false`
to close a group or attribute namespace. Standard composition and conditions
such as `allOf`, `anyOf`, `oneOf`, `not` and `if`/`then`/`else` constrain
the projected instance. Groups project as objects, numerical and string
scalars as values, arrays as empty array markers and scalar compounds as
empty objects. Use `dtype.fields` to constrain compound members.
`$ref`, `$dynamicRef`, `$recursiveRef`, `items`, `prefixItems`, `additionalItems`,
`unevaluatedItems`, `contains`, `minContains`, `maxContains` and `uniqueItems`
are unsupported in definitions.

Shapes have at most 32 axes. Names match `[A-Za-z_][A-Za-z_0-9]*`;
`N-1` and `N+1` use signed integer offsets. Validation infers `N` from
the observed extent minus the offset and requires all uses in scope to
agree. `"*"` matches one arbitrary extent without binding it. Omit `shape`
to leave rank unconstrained. Creation requires an explicit shape and
`Inputs.Dimensions` for each symbol, including those used only in chunks.

## Datatypes

Write a class name directly or use `{type: ...}` with optional constraints.
Omitted details are unconstrained during validation. Nested types are inline.

| `dtype` example | Meaning and creation requirements |
|---|---|
| `int16`, `uint64`, `float32` | Signed and unsigned integers at 8, 16, 32 or 64 bits; writable IEEE floats at 32 or 64 bits. Byte order is not a schema constraint. |
| `integer`, `float`, `number` | Any integer, any float, or either. Supply concrete `Values.Type` to write. |
| `float16`, `bitfield`, `time` | Recognized constraint names, not writable. Half precision and bitfields have reader support; HDF5 time encoding is unsupported. |
| `{type: string, length: 24, charset: ascii}` | Positive fixed byte length or `variable`; `ascii` or `utf8`. Creation defaults to variable UTF-8. |
| `{type: enum, base: int8, members: {low: -1, high: 1}}` | Require the specified member values. Use a concrete integer base and representable members for creation. |
| `{type: array, base: float64, shape: [3, 2]}` | Fixed array **per element**; 1–32 positive dimensions separate from the dataset shape. |
| `{type: compound, fields: {id: uint32, xy: {type: array, base: float32, shape: [2]}}, additionalFields: false}` | Match by field name, independent of padding and order. Extra fields are allowed by default. Creation needs concrete fields. |
| `{type: vlen, base: int32}` | [Variable-length sequences](#variable-length-sequences) with a common element type. |
| `reference` | [Object references](#object-references), not dataset regions. |
| `{type: opaque, size: 2, tag: token}` | [Opaque bytes](#opaque-values) per element. |
| `{committed: /series}` | [Named type identity](#committed-datatypes), only at the outer `dtype` level. |

## Opaque values

```yaml
dtype: {type: opaque, size: 2, tag: token}
shape: [N]
```

Provide `size` in bytes when creating a type from the schema. `tag` is
optional and may contain up to 248 bytes without NUL. For validation,
`dtype: opaque` accepts any width and tag. Omitted constraints are ignored;
`tag: ""` requires an empty tag. Supply `Values.Raw` in element order.
Opaque types also work in compound fields and named definitions.
Schema-generated compounds pack fields in sorted name order; enum members
are emitted in sorted name order.

## Committed datatypes

```yaml
required: [series, measurements]
properties:
  series:
    kind: datatype
    dtype: {type: vlen, base: int32}
  measurements:
    dtype: {committed: /series}
    shape: [N]
```

For `Create`, require the named object and give it a concrete inline
type without a shape. Use `committed` as the entire dataset or attribute
`dtype`. Supplied `Values.Type` must match the resolved physical type;
the schema supplies the path. Recording snapshots relocate object headers,
so named types and references to them require `Create`.

`Inspect` exposes the resolved type and its first absolute hard-link path
in sorted traversal. A `committed` constraint checks object identity:
hard aliases match; independent definitions and inline copies do not.
An ordinary structural `dtype` constraint accepts either representation.

## Creation

An optional dataset `storage` mapping controls creation. It does not require
that an existing file use the same layout to pass validation. Example:

```yaml
kind: group
dimensions:
  N: {minimum: 0}
  C: {minimum: 1}
required: [intensity]
properties:
  intensity:
    kind: dataset
    dtype: float32
    shape: [N, C]
    storage:
      chunks: [256, C]
      unlimited: [N]
      shuffle: true
      deflate: 4
      fill: 0
    attributes:
      required: [units]
      properties:
        units: {dtype: string, shape: [], default: counts}
```

With `N=0` and `C=3`, this initializes an empty matrix with maximum shape
`[unlimited,3]`, chunks `[256,3]` and a variable-length UTF-8 `units`
attribute. Without chunks, storage is fixed and contiguous. Deflate levels are
0–9. Set `fletcher32: true` in `storage` to append a four-byte checksum
after all other filters on each stored chunk. It defaults to false and
requires chunks when enabled. Missing tiles have no checksum. A damaged
selected chunk returns `hdf5.ErrChecksum` before decompression.
Optional `scale_offset: 7` on a chunked `float64` dataset applies
decimal scaling before shuffle and deflate. Precisions 0–15 are supported
with default zero fill and finite values. This is lossy: values within one
quantum of zero encode as zero. Omit this key for lossless storage.
Numeric `fill` initializes missing values; a scalar `default` can
initialize a dataset or attribute. Explicit values take precedence.

For the example above, after parsing the mapping into `doc`:

```go
s, err := hdf5.Compile(doc)
if err != nil { return err }
in := hdf5.Inputs{Dimensions: map[string]uint64{"N": 0, "C": 3}}
return s.Create(f, in) // f is an empty, writable and readable *os.File
```

Use `Inputs.Values["/intensity"]` for packed row-major data and
`Inputs.Values["/intensity/@units"]` to override the attribute default.
`Rows` is an alternative for fixed arrays without heap values or references.
Unused value and row paths are errors. `Links`, `LinkOrder` and
`AttributeOrder` are runtime inputs, not schema keywords.

`Schema.Create` accepts `Inputs.Links` for additional links in existing
groups. Use keyed `Inputs` literals. For example, given a group `/1`
containing a dataset `t`:

```go
in.Links = map[string]hdf5.LinkTarget{
    "/1/root":   {Hard: "/"},
    "/1/a":      {Hard: "/1/t"},
    "/1/b":      {Soft: "t"},
    "/external": {ExternalFile: "schema.h5", ExternalPath: "/1/t"},
}
```

Specify exactly one target kind. Hard targets must be absolute paths to
concrete objects. Soft and external targets may be dangling; the writer
never opens external files. `Begin` and `Define` reject links.
Creation supports integer enums, array datatypes, and zero-initialized
compound records with variable-length fields. Explicit big-endian numeric
values require `Datatype.BigEndian` and file-order `Raw` bytes.

The internal creation planner resolves concrete required `properties` and
optional nodes with supplied values. Patterns alone cannot supply names.
Use absolute dataset paths and `/@name` for attributes. Supply explicit
types for broad constraints. Unresolved dimensions and unsupported encodings
fail creation. Create in an empty staging file; sync and validate before
publication. A failed file must not be published.

## Unlimited dimensions

```yaml
dtype: float32
shape: [T, X, 4]
storage:
  chunks: [16, 64, 4]
  unlimited: [T, X]
```

With `Inputs.Dimensions` set to `T=10` and `X=100`, `Create` produces
`[10,100,4]`. `Begin` and `Define` start at `[0,100,4]` without supplied
values. In both cases `Dataset.Space.Max` is `[hdf5.Undefined,hdf5.Undefined,4]`.
`storage.unlimited` requires chunks and a nonempty list of distinct
dimension names. Order does not matter. Each name marks every matching
axis without an offset. Unlisted axes keep their initial extents. An
unlimited axis can start at zero; supply a positive chunk size.

`Append` requires
an unlimited leading axis and complete rows. The remaining extents stay
at their initial sizes during recording, including other unlimited axes.
The `dimensions` keyword constrains current extents during validation
independently of the storage settings.

## Multidimensional chunks

```yaml
dtype: float32
shape: [N, 1024]
storage:
  chunks: [64, 128]
  unlimited: [N]
  shuffle: true
  deflate: 4
```

Each band of 64 rows contains eight tiles. Supply ordinary row-major
values, not pre-tiled data. The writer pads partial edges with the fill
element, skips fill-only tiles and filters the remaining tiles separately.
Chunk dimensions must be positive and fit each fixed axis. Each unfiltered
tile is limited to 64 MiB. `Rows` can supply fixed tiles directly from
strided input without buffering a whole band.

## Sparse storage

```yaml
dtype: int32
shape: [3000, 4000]
storage: {chunks: [100, 4000], fill: -42}
```

With no initial data, this dataset reads as 12 million copies of `-42`.
Creation stores the shape and fill metadata without allocating a 48 MB
array or writing its payload. This works for contiguous datasets too.
Omitting `fill` uses the HDF5 default of zero bytes per element.
A different `default` initializes stored values and takes precedence.

For variable-length datasets, use an explicit empty value:

```yaml
labels:
  dtype: string
  shape: [N]
  storage: {fill: ""}
events:
  dtype: {type: vlen, base: int32}
  shape: [N]
  storage: {fill: []}
```

These are entries under `properties`. The string setting gives native
readers an empty string rather than a null pointer, including in partially
written chunks. `[]` also works for byte sequences. Nonempty variable-length
fills are unsupported. These settings apply to `Create` and recording.

For supplied data and recording batches, the writer compares each chunk
with the packed fill element before filtering. Only exact byte matches
are omitted. Selected fill bytes count against the read budget. A read
that needs undefined or disabled fill returns `ErrUnsupported`.

## Creation order

Supply complete lists of local names keyed by absolute object path:

```go
in := hdf5.Inputs{
    LinkOrder: map[string][]string{
        "/": {"time", "wavelength", "intensity"},
    },
    AttributeOrder: map[string][]string{
        "/intensity": {"units", "description"},
    },
}
```

`Create`, `Begin` and `Define` track and index each specified collection.
Paths in `Define` start at the new group's root. Include additional links
and generated scale attributes where applicable. Missing, repeated or
unknown names fail planning. Tracked objects support up to 65,535 attributes.
Omitted or nil lists retain deterministic untracked storage; an empty
non-nil list tracks an initially empty collection. `Define` appends new
links, and `SetAttributes` preserves existing positions and appends new
names in sorted order within each call.

`Lookup` returns `Object.LinkOrder` and `Object.AttributeOrder` as name
slices, with `nil` for untracked collections. The lookup maps and hard-link
identity are independent of creation order.

## Dimension scales

`scale` and `axes` describe physical HDF5 associations. Use the same
definitions for `Create`, `Begin`, `Define` and `Validate`. Example with `N` and `C` supplied
in `Inputs.Dimensions`:

```yaml
required: [time, wavelength, intensity]
properties:
  time: {dtype: float64, shape: [N], scale: time}
  wavelength: {dtype: float64, shape: [C], scale: wavelength}
  intensity:
    dtype: float64
    shape: [N, C]
    axes:
      - {label: time, scales: [/time]}
      - {label: wavelength, scales: [/wavelength]}
```

`scale` is a string. Each `axes` entry defaults to an empty label and no
scales. An axis can have several unique scales; validation checks their
order and object identity, including hard aliases. Targets must exist
and be declared as scales for creation. A scale cannot itself have scales
attached. Use `shape` to require equal extents; HDF5 does not require them.

The writer manages `CLASS`, `NAME`, `DIMENSION_LABELS`, `DIMENSION_LIST`
and `REFERENCE_LIST` on participating datasets. Do not supply those
attributes separately. They remain visible to `attributes` constraints.
Validation checks the reciprocal entries of declared associations with
a shared 64 MiB scale budget.

For recording, give `time` and `intensity` chunked storage with
`unlimited: [N]` and start with `N: 0`. Append both in each batch;
`wavelength` stays fixed. If `time` is in a separate group, declare
`dimensions: {N: {minimum: 0}}` at the common ancestor to enforce equal
extents across groups. Each snapshot resolves both directions of every
association using the current object addresses. In a group defined with
`Define("/run", ...)`, `/time` in `axes` names `/run/time` in the file.
Scale targets must be part of the same definition.

## Object references

Use `dtype: reference` for standard eight-byte HDF5 object references. For
example, create a dataset with `shape: [3]` pointing to two objects and null:

```go
v := &hdf5.Values{
    Type: hdf5.Datatype{Class: "reference", Size: 8},
    Shape: []uint64{3},
    References: []string{"/time", "/wavelength", ""},
}
```

`Create` accepts absolute hard-link paths, including aliases, forward
targets, self references and cycles. Soft, external and missing targets
are rejected. Supply paths in row-major element order, then declared
compound field and array order. For records and arrays include packed
`Raw` storage; the writer replaces reference slots in a copy. For VLEN
references put the paths in each child `Values`. Zero-initialized slots
without paths are null. Raw addresses alone cannot be copied between files.

Reads return the first hard path found by sorted depth-first traversal;
aliases resolve to the same `*Object`. `Field` projects the corresponding
paths. A dangling address fails the read. Recording snapshots can relocate
objects, so `Begin`, `Define` and `SetAttributes` reject caller-supplied reference types.

## Variable-length sequences

For `dtype: {type: vlen, base: int32}` and `shape: [2]`, supply two
one-dimensional values in row-major order. Each child has the exact base
type and a shape counting elements, not bytes:

```go
base := hdf5.Datatype{Class: "int", Size: 4}
v := &hdf5.Values{
    Type: hdf5.Datatype{Class: "vlen", Size: 16, Base: &base},
    Shape: []uint64{2},
    Sequences: []hdf5.Values{
        {Type: base, Shape: []uint64{1}, Raw: []byte{42, 0, 0, 0}},
        {Type: base, Shape: []uint64{0}},
    },
}
```

Use the same representation for creation, appends and attribute values.
Nested sequences repeat this rule. Variable strings and VLENs of `uint8`
or `int8` use `Variable` instead. Empty sequences have length zero. The
writer generates heap descriptors; callers supply file-order `Raw` bytes
only for the fixed-size leaves. Variable members inside records remain
limited to zero-initialized storage.

## Row sources

`Inputs.Rows` maps fixed dataset paths to file-order `RowSource` values.
The schema determines the type and shape. `Offset` and `Stride` are bytes;
zero stride means packed rows. For example, `hdf5.RowSource{Reader: traces,
Offset: 8, Stride: 64}` selects the second float64 of each eight-value row.
Only the declared rows are read. Keep the reader stable through creation.
Do not supply both `Rows` and `Values` for a path.

## Recording

`Schema.Begin` starts a recording on a fresh caller-owned file. For `Begin`
and `Recording.Define`, a leading unlimited dimension in `Inputs.Dimensions`
estimates the row count when the dataset has no entry in `Inputs.Values`.
Supply zero for no estimate. The stream starts empty, including when the
schema specifies `storage.fill` or `default`. Fixed datasets, trailing axes
and datasets with supplied values keep their requested extents.

For example, a scan matrix with `shape: [N, M]`, `chunks: [64, 1024]`
and `unlimited: [N]` starts at `[0, 1024]` with `N=36000` and `M=1024`.
The first scan occupies row zero. Finishing after 35,999 or 36,001 scans
preserves exactly that many rows. The estimate does not change schema
limits or maximum dimensions. The writer [reserves bounded index space](performance.md#recording-capacity)
when the first complete band arrives.

The initial state must pass validation. Supply matching initial rows for
all streams sharing an extent. To migrate a recording that relied on
implicit fill rows, supply those rows through `Inputs.Values` or append
them explicitly. `Schema.Create` and existing files are unchanged.

`Append` takes a batch of
absolute dataset paths and typed row arrays. The leading axis grows;
the other axes and physical type must match. Streams sharing a dimension
must still agree after the batch. Independent streams may grow at different
rates. `Append` rejects non-finite values on scale-offset streams before
any stream in the batch changes, even for partial chunks. A rejected
preflight can be corrected and retried.

`Flush` makes accepted rows visible to readers that reopen the file.
`Finish` flushes and revalidates the file, leaving it open. Serialize reads
and writes. After an I/O failure discard the recording handle. The writer
retains one partial band and completed tile references per stream. The
unpacked band (chunk height × logical row size) must fit in 64 MiB.
The index limit counts every tile, including skipped tiles. Each
dirty flush adds metadata and padded tail copies to the file; it does not
reclaim older snapshots. The superblock update is not crash-atomic.

`r.Define("/ms/function/1", groupSchema, inputs)` adds a new group and
any missing parents. Use group-rooted input paths such as `/time` and
dimensions; row sources are for initial creation only. The root schema and
each added group schema continue to constrain batches and attribute edits.
`r.SetAttributes("/", attrs)` adds or replaces a set of named values
together. Flush before inspecting changes. The [writer limits](compatibility.md#file-writer)
include 2,097,152 tile slots per growing dataset.

Use `shape: null` with a concrete dtype and no data, default or storage
for a null dataset. Scalars use `[]` and empty vectors use `[0]`.

## Provenance and checks

The idea of using JSON Schema to describe HDF5 files originated in TOM.
The vocabulary, dimension binding and datatype constraints are adapted
from TOM `0c91956d8250b87ef0b713c1669effa9d7a0ce6d`. The
[SIR example](../internal/schema/testdata/sir.json) comes from its documentation.
The fixture files
`preview.h5` and `schema.h5` come from TOM's CLI and store tests respectively,
repacked to v3 superblocks with HDF5 2.3.0 `h5repack` (`--latest` for
preview, `--low=3 --high=3` for the nested compound fixture).
`preview.json` and `links.json` serialize the corresponding YAML schemas.
Run `go test ./internal/schema` for adapted TOM tests and
producer checks. The producer checks use focused constraints; they are
not yet complete schemas for file creation.
