# hdf5

Run `hdf5 help COMMAND` for flags. Use absolute paths. `--json` switches
structured output from YAML to JSON. Exit codes: 0 success, 1 mismatch,
2 usage or operational failure.

- `dump FILE [PATH] [--depth N] [--limit 10] [--attributes-only]`:
  inline small numeric/string arrays. Attributes use `_` and leading
  underscores in native names double. Datasets with attributes use `value`.
- `tree FILE [PATH] [--depth N] [--attributes] [--fields] [--storage]`:
  display groups, `@attributes`, `.fields`, hard aliases (`=>`) and
  symbolic links (`->`). External targets are never opened.
- `info FILE [PATH] [--recursive]`: file totals or physical object metadata.
- `read FILE PATH [--slice '0:10:2,:'] [--field a,b] [--format csv]`:
  zero-based start:stop:step per axis, excluding stop. Integer indices
  preserve rank. Select attributes with `/@name` or `/dataset/@name`.
  CSV accepts scalars, vectors, matrices and vectors of flat records.
  Use slices for large data: a selection has a 64 MiB read budget and
  a one-million-element presentation limit.
- `version`: report Go and build information.

## Schemas

`schema FILE [--defaults] [--storage] [--generalize]` emits a standalone
[schema](schema.md) after checking it against the source. Native attribute
names go under `attributes.properties`. Defaults capture simple scalars,
not measurements. Storage includes supported chunks, fills and filters.
Hard aliases and symbolic links cannot be represented and cause errors.
Generalization uses independent wildcards; equal lengths do not imply a
relationship. Bind axes explicitly with `--dimension 'N=/time:0,/data:0'`.

`check SCHEMA` compiles a YAML or JSON document. `validate FILE SCHEMA`
validates structure and scalar constraints, not array contents. Use `-`
for a document on stdin.
