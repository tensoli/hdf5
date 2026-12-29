# Working on HDF5

Read [README.md](README.md) and `DECISIONS.md` when present at the start of
each session. Use the [release criteria](README.md#release-criteria) and
[supported profile](docs/compatibility.md#support-matrix) to prioritize work.
Keep the library, CLI and test suite independent of downstream applications.

## GitHub workflow

- Keep `main` as the only permanent branch. Start from a GitHub issue
  and branch from current `main` as `fix/<number>-<slug>` or
  `feature/<number>-<slug>`.
- Verify locally before pushing. Open a pull request against `main` with
  `Closes #<number>` so the merge closes the issue.
- “Close MR” means squash-merge the pull request after CI and Compatibility
  pass on its latest commit. Delete the merged branch and fast-forward
  local `main`. Tag releases from `main`.

## Design and implementation

- Keep the standalone command in `cmd/hdf5` and CLI parsing and presentation
  in `internal/cli`. Keep Cobra and YAML imports out of library packages.
  Test the [command contract](docs/cli.md) against the compatibility corpus.
  Check creation against original constraints before publishing staged files.

- Write the library in pure Go. Keep cgo, libhdf5 and external HDF5 tools
  out of the runtime. Use independent implementations for verification.
- Reuse `internal/format` for bounded reads, checked sizes, metadata fields
  and checksums. Keep metadata byte order separate from payload datatypes.
  Report absolute file offsets and object paths for malformed input.
- Keep on-disk addresses relative to the superblock base. Preserve the
  hard-link graph by address. Separate metadata traversal from dataset
  payload reads and never dereference external links during inspection.
- Decode filters in reverse order with each chunk's mask. Keep partial
  reads independent of unrelated chunks. Compare decoded payloads against
  `h5dump`, preserving integer widths and floating-point bit patterns.
- Document new encodings in the compatibility matrix with independent
  reference cases. Identify unsupported encodings explicitly in errors;
  never silently omit unsupported data during validation.
- Keep application-specific structures in shared schema files. Use the
  same definitions for initialization, writing, reading and verification.
  Keep schema-free inspection possible. Distinguish validation constraints
  from the concrete choices needed to create a file.
- Keep `internal/format` independent of `internal/schema`. Check changes
  to the [validator](docs/schema.md) against positive and negative schema cases.
  Inspect arrays by metadata and read scalar values independently of previews.
- Keep [storage settings](docs/schema.md#creation) independent of validation.
  Use fresh staging files and check generated files with external HDF5
  readers, including attribute discovery and cross-chunk reads.
- Preflight complete append batches before changing buffers or file contents.
  Test rejected batches, independent streams and snapshots after flush.
- Keep large reads bounded. Check file offsets, lengths, dimension products
  and allocation sizes before use. Test malformed and truncated input.
- Review public Go interfaces, schema syntax and file-format changes with
  the user before implementing them. Show concrete examples. Ask before
  adding dependencies or changing architectural boundaries.

## Verification

- Keep [CI and Compatibility](README.md#continuous-integration) passing
  before tagging a release. Keep native tools and h5wasm confined to
  verification. Report skips explicitly; the Linux reference jobs require
  all tests to run.

- Put public API tests and benchmarks in `tests/`. Keep runnable package
  examples beside `hdf5.go` so Go documentation associates them with the API.

- Commit each completed phase after verification, including its tests and
  documentation. Continue to the next phase unless a review decision is
  required. Keep unrelated work out of phase commits.
- Format changed Go files with `gofmt` and run `go test ./...` and
  `go vet ./...` from the module root. See the
  [development commands](README.md#development) for fuzzing and benchmarks.
  Add focused tests for new encodings and data operations.
- Use the original files in the [fixture inventory](testdata/README.md)
  for reader checks. Record producer version, scenario, relevant encodings and the
  reference tool version for each fixture when known. Preserve originals.
  Test repacked copies separately and report any conversion requirement.
- Check generic HDF5 changes against the [NetCDF-4 corpus](testdata/README.md#netcdf-4).
  Keep producer conventions in fixtures and callers. For both models, verify
  original inputs and independently check Go-created files with `ncdump`
  and HDF5 tools. Compare dimensions, associations, types, order and values;
  opening a file is insufficient. Report skipped cases and remove each
  known-gap skip when coverage lands.
- Modernize copies of synthetic fixtures with `h5repack` when needed. Verify
  the resulting headers, indexes, links and values with independent tools.
  Do not implement legacy encodings solely to accommodate a test fixture.
- Compare paths, links, attributes, datatypes, current and maximum dimensions,
  and decoded values with an independent reader such as h5py or `h5dump`.
  Include partial reads across chunk boundaries and the final partial chunk.
- Check writer output independently. Reopen after multiple append batches,
  verify shared dimensions and values, and compare logical content with
  equivalent producer output. A same-library round trip is insufficient.
- Exercise creation and validation with the same schema. Check previews,
  selected reads and the failing object path for a mismatched file.
- Report which fixtures, API and CLI paths and independent checks passed,
  failed or were unavailable. Downstream integration tests belong in the
  consuming projects.

## Documentation

Keep topic references and the schema definition in `docs/`. Keep project
metadata at the root and fixture notes in `testdata/README.md`.

Keep `README.md` and `AGENTS.md` current in the same change as the behavior
or conventions they describe. Update the README with supported features,
limitations, installation, usage and public interfaces as they become
available. Keep planned features distinct from verified behavior. Update
this file when development or verification requirements change. Record
agreed substantive decisions and their rationale in `DECISIONS.md`.
