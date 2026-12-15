# HDF5 compatibility study

The profile below is based on the
[six original files](../testdata/README.md) and their repacked copies using
HDF5 2.3.0. All originals have superblock v2, 8-byte offsets and lengths,
object headers v2 and layout messages v3.

## NetCDF-4

Initial [reference corpus](../testdata/README.md#netcdf-4), generated with
NetCDF 4.10.1 and HDF5 2.3.0. The seven checked-in CDL cases produced
superblock v2. These are reader observations, not writer acceptance.

| Case | Observed result |
|---|---|
| classic | Reads scalar, character and coordinate data and filtered `[2,2]` chunks crossing both axes, including partial edges. |
| groups | Reads nested numeric and variable string data and resolves a shared parent scale. |
| numeric | Reads all integer widths, float32/64, including big-endian int16 and float64. |
| unlimited | Reads `[2,3]` with both maxima unlimited. The original uses a v1 chunk tree. Rechunked copies use V2 trees with and without deflate. |
| sparse | Reads unallocated contiguous float32 and chunked int32 data with explicit fill values. |
| vlen | Reads the named sequence type and inline dataset and attribute copies, including sequence boundaries and signed values. |
| types | Reads named enum, opaque and compound definitions and the inline nested compound payload. |
| dense, large | Reads all 256 integer attributes and a 70,000-byte text attribute in a huge heap object. |
| links | Resolves all 257 links through an indirect heap and multilevel name index. |

`DIMENSION_LIST` uses variable-length object references; `REFERENCE_LIST`
uses compound records containing references. The classic case resolves
`/sample` to `/t` and `/x` and checks the reverse reference from `/t`.
For both models `ncdump` verifies the format,
dimensions, axis associations, integer types and coordinate and matrix
values of a [small Go-created file](../tests/scales_test.go) and [filtered matrices
with one and two unlimited axes](../internal/format/indexes_test.go).

All ten [corpus rewrites](../testdata/README.md#netcdf-4) matched the original
model and complete logical `ncdump` output and passed `h5diff`. The writer
emits superblock v3 rather than v2. After accounting for that version,
`ncdump -s` matched all ten files, including the explicit empty string
and sequence fills in `groups` and `vlen`. Native HDF5 also verified
[unwritten values](../testdata/README.md#empty-variable-length-fills)
before and after appending data.

## Metadata reader

`internal/format.Inspect` reads superblock v2/v3 with 8-byte offsets and
lengths, including a leading user block. It verifies metadata checksums,
follows v2 object header continuations and visits each hard-linked address
once. It identifies soft and external links without following them.
Lookup and validation resolve local soft links with bounded traversal.

The six original fixtures contain 178 distinct objects. Their hierarchies
and corresponding converted copies have been checked against `h5dump`.
The reader retains numeric attribute bytes and resolves fixed and
variable-length string attributes. Inspection does not fetch dataset chunks.

Dense links and attributes use unfiltered fractal heaps with seven- and
eight-byte IDs respectively. The reader follows indirect blocks, managed
objects and indirectly indexed huge objects. V2 name indexes include both
internal and leaf records. Tracked creation order is read from compact
messages or dense entries and checked against any creation-order index.
Shared datatype messages resolve by object address after hard-link traversal.
The target must have a local hard-link path. Filtered heaps, shared message
tables, other shared message kinds, legacy object headers and virtual datasets
are unsupported. Per-block and aggregate byte limits, graph depth and
continuation counts bound traversal.

## Dataset reader

The internal reader selects row-major rectangles by start, count and
optional stride on each axis. Local soft links resolve relative to their
group or the root, with a hop limit. External targets are rejected.
Callers bound the result, individual blocks and cumulative file reads.
Preview skips payload reads for oversized arrays and complex types.

- Storage: compact, contiguous, single and implicit chunks, V1 and V2
  chunk B-trees, fixed arrays and extensible arrays. Array indexes support
  paging. Extensible arrays support the standard six-direct-block and
  62-direct-block profiles, including indirect blocks. A read retains up
  to 64 verified array blocks within 1 MiB and the source limit, or the
  last V2 search path. Missing storage uses the dataset fill message.
  Undefined or disabled fill is unsupported.
- Filters: per-chunk masks, deflate, shuffle, Fletcher32 and TUP's
  decimal scale-offset encoding for little-endian float64. Other
  scale-offset modes and unknown active filters are rejected.
- Values: exact-width signed and unsigned integers, float32/64, strings,
  typed and nested variable-length sequences and fixed-size compound projections.
  Sequence expansion is bounded by the block limit and read budget.
- Standard object references resolve against the hard-link graph, including
  array, compound and VLEN members. Region and generalized references are
  unsupported. See the [creation contract](schema.md#object-references).
  The reader retains packed bytes for other fixed-size elements.

All six originals and six test conversions matched the reference payloads.
The converted SIR compound uses datatype message v5 with the same packed
field encoding as v3. Boundary tests include the last partial PDA chunk,
strided traces, method bytes crossing chunks and a deliberately corrupted
unselected chunk.

## File writer

The writer emits standard v3 superblocks, v2 object headers, compact or
dense hard, soft and external links and attributes, little- or big-endian
numerical data, packed compounds, enums, tagged opaque values, arrays, fixed and variable strings
and typed variable-length sequences. Variable-length compound fields require
zero-initialized records. It supports
contiguous data and [multidimensional tiles](schema.md#multidimensional-chunks), including decimal scale-offset
for float64, shuffle, deflate and optional Fletcher32 checksums in that
order. The writer skips [fill-only
storage](schema.md#sparse-storage). Arbitrary edits of existing archives
are outside this profile.

The writer selects a single-chunk descriptor for a fixed dataset with
one tile, a fixed array for other fixed grids, an extensible array for
one unlimited axis and a V2 B-tree for multiple unlimited axes. Array
pages hold 1,024 entries. The [schema](schema.md#unlimited-dimensions)
supports multiple unlimited axes and leading-axis appends.
The writer bounds materialized grids at 2,097,152 slots including holes,
unfiltered chunks at 64 MiB and packed V2 chunk records at 64 MiB per
dataset. These are writer memory limits, not read limits.

Links and attributes switch independently to dense storage above eight
entries or when an encoded message exceeds 65,535 bytes. Dense entries
above 4 KiB use a separate huge-object index. The writer bulk-loads name
indexes and allocates up to two equal-size rows of direct heap blocks.

All six originals were read and recreated through explicit Go object trees
and compared with `h5diff`. PDA data was rewritten losslessly from decoded
values. Separately, all 16 decimal precisions were compared with `h5repack`
using `h5diff` and `h5dump`. TUP uses seven decimal places.

## Application requirements

| Source | Structures needed |
| --- | --- |
| TIS | Compact and dense links, fractal heaps and v2 name indexes, header continuations, contiguous scalars, unfiltered chunks with v1 B-trees, global heaps for variable-length data |
| TUP | Symbol-table groups with local heaps and v1 group B-trees, contiguous graphs, fixed-size chunked PDA datasets with v1 chunk B-trees |
| Both | Scalar and simple dataspaces, attributes, little-endian unsigned 8/16/32/64-bit and signed 64-bit integers, float32/64, fixed and variable UTF-8 strings, packed compounds and variable-length bytes across the corpus |
| TOM | Additional metadata and link cases in the [schema requirements](requirements.md#tom), including null dataspaces and big-endian descriptors |
| Modern output and converted files | Superblock v3, layout v4/v5 chunk descriptors: extensible array, fixed array and single chunk; retain layout v3 decoding |

PDA writes apply floating-point decimal scale-offset (filter 6, precision
7), shuffle (2, element size 8), then deflate (1, level 4). Decode in
reverse order respecting per-chunk filter masks. Existing TUP uses
`scigolib/hdf5` at `a213454cd865` for graph storage and native HDF5 for
PDA data and attributes. The [upstream Go library](https://github.com/scigolib/hdf5)
demonstrates bounded random access and chunk iteration but documents missing
scale-offset decoding and limitations with hard-link cycles. Both matter
here. No library dependency has been selected.

## Conversion experiment

Each conversion started from the original in a separate temporary directory.
`h5diff -c` reported no differences or incomparable objects. Recursive
`h5ls` and `h5dump -H` agreed after removing the filename banner. For plain
`--latest`, `h5dump -pH` also matched after excluding physical offsets.
`h5debug` at object addresses from `h5ls -vr` revealed a different picture:

| Original | Chunked datasets | v1 indexes after `--latest` | With explicit chunk shapes |
| --- | ---: | ---: | --- |
| `tis-mrm.hd5` | 5 | 4 | 5 extensible arrays |
| `tis-profile.hd5` | 18 | 16 | 18 extensible arrays |
| `tis-sir.hd5` | 9 | 8 | 9 extensible arrays |
| `tup-pda.hd5` | 2 | 2 | 2 single chunks |
| `tup-boundary.hd5` | 2 | 2 | 2 fixed arrays |
| `tup-graph.hd5` | 0 | 0 | Contiguous only; no rechunking |

Plain `--latest` changed all six superblocks to v3 and replaced TUP's
symbol-table groups, but retained 32 of 36 v1 chunk indexes. For the five
chunked files, a second experiment supplied `-m 1` and a `-l` option for
**every** chunked dataset, repeating the original dimensions. These copies
also passed `h5diff -c` and `h5dump -H` comparison. This is evidence for
these files only, especially given the lossy PDA filter.

Example from the project root, using fresh output names:

```sh
h5repack --latest testdata/tup-boundary.hd5 latest.hd5
h5repack --latest -m 1 -l /pda/scan:CHUNK=128x2 \
  -l /pda/channel_1:CHUNK=128 testdata/tup-boundary.hd5 rechunked.hd5
h5diff -c testdata/tup-boundary.hd5 rechunked.hd5
h5ls -vr rechunked.hd5
```

Use `h5debug rechunked.hd5 ADDRESS` with a dataset's reported location.
Inspect the layout message and index type, not just the superblock.
HDF5 2.3.0 emits layout **v5** for the explicitly rechunked TUP PDA
datasets, including both single-chunk and fixed-array cases.

## Compatibility policy

Read the observed producer structures and write modern files.
This covers original archives without changing TOM's stored bytes or
requiring a conversion utility at runtime. Limit legacy work to the
encodings above. Repack outdated synthetic application fixtures and
check the resulting layouts independently.
