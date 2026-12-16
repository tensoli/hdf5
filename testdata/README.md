# HDF5 compatibility fixtures

The six files below are original, unrepacked outputs from independent
writers using synthetic inputs and loopback tests. They are fixed test
inputs; running the suite does not require the original applications.
Go 1.27.5 on darwin/arm64; reference HDF5 tools 2.3.0. Temporary Go
test overlays copied closed files before test cleanup. No production
writer changes. Regeneration can change UUIDs, timestamps and file bytes.

| Fixture | Producer test or scenario | Reference observation |
| --- | --- | --- |
| `tis-sir.hd5` | `TestCalibratedSIRRecording` | Three channels, intensity `[1, 2, 3]`, NaN product masses and five calibration coefficients |
| `tis-mrm.hd5` | `TestRecordedMRMRetainsTransitionOrdinals` | Minimal projection, two transitions at the same precursor, intensity `[10, 30]`; not a full run |
| `tis-profile.hd5` | `TestNamedAcquisitionRecording` | Three raw events, two continuum rows with raw indices `[0, 2]` and samples `[2, 0, 4, 0]` |
| `tup-graph.hd5` | `TestRunGraphStartsAfterMarkerAndUsesSampleCadence` | SM pressure `[2, 4]`, temperature `[6]`, BSM flow and UTF-8 units |
| `tup-pda.hd5` | `TestPDAArchiveCutsMixedBatchAtSampleBudget` | Two scan rows `[1, -2]`, paired channel, calibrated axis |
| `tup-boundary.hd5` | Additional offline scenario below | 129 rows with 128-row chunks, one final partial chunk per dataset |

Producer revisions: TIS `cbe562b1364d7d07c9de3d6151af220ca4423dbe`,
TUP `d770f008b5b49f72897bb37017ace5252a58c587`. Consumer baseline:
TOM `0c91956d8250b87ef0b713c1669effa9d7a0ce6d`.

The boundary case uses TUP's paired PDA test setup and calibration at
20 Hz. After a time-zero marker, send 129 paired regular spectra and
traces at 50 ms intervals. For zero-based row `i`, set the two samples
to `[3+i, -3]`, baseline 1, scale 3, and the first trace channel to `5+i`
with reference 1 and scale 2. Finalize normally through the spool writer.

## Chunk checksums

`TestFletcher32` compares odd and even tile sizes with `h5dump` and
`h5repack`, then checks payload and trailer corruption in memory.
`TestNetCDFScaleOutput` checks `ncdump -s` filter metadata and values in
both models. `TestUnlimitedRecording` covers checksummed snapshots.

## Chunk indexes

`TestNativeChunkIndexes` uses [h5cc](make-indexes.c) with V110 format
bounds to generate sparse fixed, extensible and V2 tree indexes with
and without deflate. It selects isolated points through slot 1,050,000
under a 32 KiB budget. `TestLargeArrayIndexes` and `TestIndexedAxes`
compare Go-created data with `h5dump` and damage index pages, indirect
blocks and leaves to check selection isolation. `TestIndexedModels`
checks both models with `ncdump` and `h5dump`. `TestRepackedChunkTree`
forces `[1,1]` chunks in separate copies of the unlimited case; the
original file needs no conversion.

## Multidimensional chunks

`TestTileEdges` writes a big-endian `[5,3,7]` array in filtered `[2,2,3]`
tiles from packed values and strided rows. `h5dump` checks the layout,
full payload and a strided selection through a sparse tile. The unlimited
case uses an extensible index. `TestTiledRecording` checks reopened
snapshots across band boundaries and a rejected multi-stream batch.
`TestNetCDFScaleOutput` includes a filtered `[1,2]` tile with a partial
edge in both models.

## Sparse storage

`TestNativeSparse` builds [a partial v1 chunk tree](make-sparse.c) with
`h5cc`, HDF5 v1.8 format bounds and a big-endian fill element. `h5dump`
checks Go-created allocations, mixed chunks and recording snapshots.
`TestSparseModels` checks dimension associations, types, order and values
with `ncdump` in both models.

## Dimension scales

`TestDimensionScales` exercises labels, multiple scales on one axis, an
unattached axis, hard aliases and sharing across groups. With `h5cc` the
[native H5DS check](check-scales.c) inspects the Go output. The NetCDF
classic and groups cases supply independent reader inputs.
`TestNetCDFScaleOutput` uses `ncdump -k` and `ncdump` to check Go-created
coordinate and matrix datasets with one unlimited dimension in the classic
model and two in the enhanced model. Only tests supply the classic-model
marker. `TestUnlimitedRecording` reopens partial and complete row batches,
including a second unlimited axis with zero extent, and checks the final
maxima and payload using `h5dump`.

## Object references

`TestObjectReferences` creates a compressed cyclic graph in Go and checks
the VLEN attribute with `h5dump -a /axes`. A whole-file dump with HDF5
2.3.0 recurses through the cycle. With `h5cc` available the test builds
[a bounded native check](check-references.c) in a temporary directory.
It dereferences each edge once and compares object tokens, including
hard-link aliases. The NetCDF classic case supplies independent reader input.

## Opaque values

`TestOpaque` checks a named two-byte type with `ncdump`, compares the
tag and payload with `h5dump`, then reads an independent `h5repack -L`
rewrite. `TestOpaqueFields` covers compound fields and tag boundaries.

## Committed datatypes

`TestCommitted` checks a Go-created named VLEN type with `ncdump` and
[native HDF5](check-committed.c). The probe compares object tokens,
reference counts and values for dataset and attribute uses, then writes a
fresh V110-bound file with a shared integer type for the Go reader.
`TestCommittedIdentity` distinguishes aliases from structurally equal
types. `TestCommittedTarget` corrupts and reseals an object header.

## Empty variable-length fills

`TestEmptyFill` checks Go reads and uses a [native HDF5 probe](check-empty-fill.c)
to verify user-defined fills, non-null empty strings and zero-length
sequences in contiguous and chunked storage. It repeats the check after
an append fills the last partial chunk.

## Variable-length sequences

[`sequences.h5`](sequences.h5) was generated with the
[independent HDF5 producer](sequences.c), HDF5 2.3.0 with V110 bounds.
It contains anonymous big-endian int32 sequences, an attribute, empty
elements and nested sequences. Superblock v3, contiguous datasets.
Build the producer with `h5cc` and pass a fresh output filename.
`TestReferenceSequences` checks the Go recreation with `h5dump` and `h5diff`.

## NetCDF-4

Run `go test -count=1 -v ./internal/format -run TestNetCDFReference`
with `ncgen`, `ncdump` and `h5dump` on `PATH`. See the
[baseline and gaps](../docs/compatibility.md#netcdf-4). The test generates fresh
originals without repacking. All ten input cases run when tools are available.
Use `-run TestNetCDFRewrite` to rebuild each tree with the generic writer,
compare with `h5diff`, and compare `ncdump -k`, logical CDL and `ncdump -s`
using a common output name. The comparison accounts for the [superblock
version](../docs/compatibility.md#netcdf-4). Missing tools are reported as skips.

The [CDL inputs](netcdf/) use `ncgen -k nc7` for `classic` and `-k nc4`
for the enhanced model. [Generated cases](../internal/format/netcdf_test.go)
add 256 attributes, a 70,000-byte text attribute or 256 extra datasets.
`TestDeepDenseAttributes` also generates 1,400 text attributes with
`ncgen` to exercise nested indirect heap blocks and multilevel V2 B-trees.
It checks every value and corrupts copies of each metadata block class.
`TestCreationOrder` compares nonalphabetical compact and dense collections
against `ncgen` outputs for both models using `ncdump` and `h5dump -q
creation_order`. It also damages and reseals order indexes to check that
their entries agree with the name indexes.
The test runs `ncdump -s` and `h5dump -pBH` and compares supported fixed
payloads with `h5dump -b FILE` and strings with their source literals.
For example, using a fresh output path:

```sh
ncgen -k nc7 -o classic.nc testdata/netcdf/classic.cdl
ncdump -s classic.nc
h5dump -pBH classic.nc
```

## Cross-chunk reference reads

Run in this directory:

```sh
h5dump -d /ms/method/yaml -s 254 -c 4 tis-sir.hd5
h5dump -d /pda/scan -s 127,0 -c 2,2 -m %.17g tup-boundary.hd5
h5dump -d /pda/channel_1 -s 127 -c 2 tup-boundary.hd5
```

Expected bytes: `[32, 32, 115, 108]`. Expected scan rows:
`[42.999999966666664, -1.3333333333333333]` and
`[43.333333366666665, -1.3333333333333333]`. Channel: `[65.5, 66]`.
Use these decoded values to check scale-offset and chunk selection.
See the [physical format study](../docs/compatibility.md) for conversion results.
