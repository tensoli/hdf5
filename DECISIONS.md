# HDF5 decisions

## 2026-12-15 — Prioritize the three applications (accepted)

Build a pure Go reader, writer and verifier with no runtime libhdf5 or cgo.
Start with TIS, TUP and TOM instead of comprehensive historical HDF5
coverage. Standard-tool interoperability and exercising all three applications
are release requirements. This trades broad compatibility for a smaller
initial implementation. The exact [reader profile](compatibility.md) is
still under review.

## 2026-12-15 — Reuse TOM's schema work (accepted)

Use TOM's completed HDF5 vocabulary and tests as the validation baseline
instead of introducing another schema language. Producers and TOM should
share schema files. Extract the reusable validation logic, keeping TOM's
type revisions and diagnostics at the application boundary. Validation
does not uniquely specify file creation; review any additions separately.
See [requirements](requirements.md#tom).
