# HDF5 compatibility

## Support matrix

The library reads a subset of HDF5 and writes a modern profile.
**Read** includes inspection and selected payload reads.
**Create** means `Schema.Create` on an empty file. **Record** includes
initialization and snapshots; only eligible datasets grow. **Validate**
describes what the schema can require, not everything the reader checks.

| Feature | Read | Create | Record | Validate |
|---|---|---|---|---|
| Superblock, user block | v2/v3, 8-byte addresses and lengths, optional prefix | v3, no prefix | Same | Readable root, no version constraint |
| Object headers | v2 with continuations | v2 | v2 | Object kind |
| Groups and attributes | Compact, dense; legacy symbol-table groups | Compact or dense automatically | Same, including late groups and attribute edits | Names, patterns, required children and attributes |
| Tracked creation order | Links and attributes | Explicit ordered lists | Preserved across edits | No order constraint |
| Hard aliases, cycles, soft and external links | Graph; local lookup only | All four | No additional links | Local resolved paths; no external traversal |
| Scalar, simple and null dataspaces | Yes | Yes except null attributes | Same | Rank, current extents, relationships, null vs empty |
| Maximum dimensions | Fixed, finite maxima and unlimited | Current or unlimited per axis | Grow leading unlimited axis only | Current shape only |
| Numbers | Signed/unsigned, IEEE float, both byte orders | 8–64 bit standard integers, float32/64 | Same | Class, width, scalar value; not byte order |
| Half precision and bitfields | Packed; scalar float16 validation | No | No | Physical type |
| Strings | Fixed and variable | ASCII and UTF-8 | Same | Charset, length, scalar value |
| Compound, enum, array, opaque | Packed data, field projection | Yes, with variable-field limits below | Same for eligible types | Recursive structural constraints, opaque size/tag |
| Variable-length sequences | Bytes, typed and nested | Yes | Yes | Base type, not elements |
| Committed datatypes | Local hard-linked definitions | Yes | No | Identity or structural match |
| Object references | Standard 8-byte, including null | Local hard targets | No | Type; no general target constraint |
| Dimension scales | Labels, attachments and reverse references | Yes | Fixed and appendable scales, labels | Name, labels, ordered associations |
| Layout messages | v3/v4 and chunked v5 | Contiguous or chunked | Fixed or chunked, growth requires chunks | No layout constraint |
| Chunk indexes | Single, implicit, fixed/extensible arrays, v1/v2 trees | Automatic modern subset below | Same | No index constraint |
| Sparse regions | Defined/default fills | Omit unwritten regions and fill-only tiles | Same | Scalar values only, not allocation |
| Shuffle, deflate, Fletcher32 | Per-chunk masks and verification | Optional pipeline | Same | No filter constraint or whole-file checksum scan |
| Scale-offset | Little-endian float64 decimal profile | 0–15 digits, default fill | Same | No precision constraint |
| Data access | Whole datasets, rectangular and strided selections, complete attributes | Packed values or fixed row sources | Coordinated full-row batches | Scalar constraints and array metadata |

### Outside the supported profile

- **Encodings:** superblocks v0/v1, v1 object headers, legacy compound
  encodings, layout v1/v2, virtual datasets, filtered metadata heaps and
  shared-message tables. Reading legacy group indexes does not imply
  general support for legacy files.
- **Values:** HDF5 time, region and generalized references, non-IEEE floats,
  arbitrary bit precision and custom numeric conversions. No general
  nonempty variable-length members inside written compound records.
- **Sparse variable-length fills:** With HDF5 1.14.6 and 2.0.0, a read of
  an unallocated chunk after an append can attempt a heap write on a
  read-only file. The [native probe](../testdata/check-empty-fill.c) checks
  a native-written control first. Only if that reader requires write intent
  for its own sparse strings does it check the appended labels in a writable
  memory image. The original file stays sparse and unmodified.
- **Filters:** no plugin loader, SZIP, N-bit, integer scale-offset or
  arbitrary custom pipelines. An unknown active filter fails decoding;
  metadata inspection alone does not prove the data can be read.
- **Operations:** no arbitrary point lists, unions of hyperslabs, in-place
  archive editing, external raw storage access, virtual file drivers,
  MPI/parallel HDF5, SWMR protocol or transaction recovery. Callers
  serialize snapshot access and inspect again after a flush.
- **Validation:** no array element predicates or schema references. See
  [schema limits](schema.md#validation) and [recording limits](schema.md#recording).

The tables describe implemented paths, not certification of every combination.
Independent checks cover the files and operations listed below. Other
producer versions, arbitrary filter combinations, nonstandard index
parameters and cross-platform performance remain unverified.

## Reference coverage

The [six original files](../testdata/README.md) need no conversion.
All have superblock v2, 8-byte offsets and lengths, object headers v2
and layout messages v3. Repacked copies exercise newer encodings in a
separate [conversion experiment](#conversion-experiment) with HDF5 2.3.0.

## NetCDF-4

The [reference corpus](../testdata/README.md#netcdf-4) was generated with
NetCDF 4.10.1 and HDF5 2.3.0. The seven checked-in CDL cases produced
superblock v2. The table describes reads; rewrite comparisons follow.
Coverage includes the HDF5-based classic and enhanced models. Applications
provide NetCDF conventions. There is no NetCDF API, automatic convention
inference or support for the separate CDF-1, CDF-2 and CDF-5 binary formats.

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
- Filters: per-chunk masks, deflate, shuffle, Fletcher32 and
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
using `h5diff` and `h5dump`.

## Archive optimization

[`Optimize` and `OptimizeTo`](../README.md#archiving-completed-recordings)
use a temporary file in the destination directory on Linux and macOS.
The filesystem must support directory sync and atomic rename for replacement
or hard-link creation for a new destination. Other platforms return
`ErrUnsupported`. The source must be a closed regular file. Publication
preserves its permission bits.

The archive contains the final reachable objects, preserving link targets,
tracked order, references, dimension scales, labels, fill values and decoded
data. Eligible unlimited dimensions become fixed at their final extents.
NetCDF-4 markers preserve unlimited dimensions. Empty checksummed arrays
retain unlimited axes where needed for chunked storage.

Small arrays normally use contiguous storage. For numeric arrays of at least
4 KiB, the writer samples the beginning, middle and end with DEFLATE level 4,
shuffle for multibyte elements and Fletcher32. It selects compression when
the sample saves more than 5% plus 128 bytes. The target is 256 KiB per
chunk. Sparse grids and existing checksums can require chunking independently
of compression. Variable-length payloads stay in global heaps. Scale-offset
data is rebuilt from decoded values without applying scale-offset again.

The writer streams selections with a 64 MiB block limit and uses the
[writer limits](#file-writer). It rejects unsupported content before
publication, including user blocks, trailing data, superblock extensions,
object comments, null attributes, disabled fills, nonempty variable-length
fills and finite maximum dimensions larger than current extents.

## Fixture coverage by encoding

| Feature | Reference cases |
| --- | --- |
| Metadata | Compact and dense links, fractal heaps, v2 name indexes and header continuations in `tis-*`; symbol-table groups with local heaps and v1 group B-trees in `tup-*` |
| Original storage | Contiguous scalars and vectors, v1 chunk B-trees for unfiltered streams and filtered matrices, global heaps for variable-length data |
| Values | Scalar and simple dataspaces, attributes, little-endian unsigned 8/16/32/64-bit and signed 64-bit integers, float32/64, fixed and variable UTF-8 strings, packed compounds and variable-length bytes |
| Schema validation | [Additional fixtures](schema.md#provenance-and-checks) cover links, cycles and big-endian data |
| Modern output and converted files | Superblock v3, layout v4/v5 chunk descriptors: extensible array, fixed array and single chunk |

The original PDA fixtures use floating-point decimal scale-offset (filter 6, precision
7), shuffle (2, element size 8), then deflate (1, level 4). Decode in
reverse order respecting per-chunk filter masks. The original TUP producer
used `scigolib/hdf5` at `a213454cd865` for graphs and native HDF5 for PDA
data and attributes. See [offline integration results](verification.md)
for the shared Go implementation.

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

Define support by encoding and operation. Keep original files from
independent writers as compatibility fixtures, and verify converted copies
separately. Extend the profile with reference cases that demonstrate the
new behavior. Reading supported files requires no runtime conversion.
