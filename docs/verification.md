# Offline integration results

Tested on darwin/arm64 with HDF5 tools 2.3.0 and library `cc8b8f0`.
All three applications pin the published Go module. The measurements
use loopback or generated data. No live instrument or service was involved.

## Compatibility

- The original [producer corpus](../testdata/README.md) and repacked copies
  passed the library reference checks. TIS read all three original
  functions. TUP opened the three original runs, enumerated graphs and
  read the last PDA rows where present.
- TIS recorded SIR, MRM, profile, sweep and mixed-stream runs. `h5dump`
  read all five files. `h5diff` matched the datasets from the original
  SIR, MRM and profile files except for two dispatched headers. Binary
  dumps of the headers matched after excluding the 36-byte run UUID,
  checked against each file's root attribute. The new profile also
  includes an empty uint16 sample column. The minimal MRM test now
  initializes method YAML and a header dataset.
- The mixed case exercised a late function after an active read, a reused
  raw input buffer, both sample widths, an empty centroid scan, compound
  windows and incomplete close. `h5dump` confirmed offsets `[0,2,2,3]`
  and the window `(0,2,25,30)`. A separate dynamic recording test
  produced a null dataspace and 5,000 chunks with readable final rows.
- TUP recorded graph and paired PDA files matching the originals in
  `h5diff`, including seven-decimal scale-offset on the new PDA streams.
  Viewer, offline, MCP, failed-publication and independent timing tests passed.
- Temporary Go test overlays captured application output before cleanup.
  TOM compiled each producer's embedded YAML through its store definition,
  validated files and generated previews with budgets 0 and 512. Selected
  PDA and profile values were `[1,-2]` and `[4,0]`. Deliberate mismatches
  reported `/pda/scan` and `/ms/function/1/continuum/sample_type`.

## Performance observations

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

Short fuzz runs exercised metadata inspection, binary fields and
scale-offset decoding. The [format limits](compatibility.md) and
[snapshot durability limits](schema.md#recording) still apply.
