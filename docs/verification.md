# Historical offline integration results

These results cover the [original integration requirements](original-requirements.md).
See the [release criteria](../README.md#release-criteria) for current library checks.

Tested on darwin/arm64 with HDF5 tools 2.3.0 and library `cc8b8f0`.
All three applications pinned the published Go module. The measurements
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

See [application timings, memory and output sizes](performance.md#application-measurements).

Short fuzz runs exercised metadata inspection, binary fields and
scale-offset decoding. The [format limits](compatibility.md) and
[snapshot durability limits](schema.md#recording) still apply.
