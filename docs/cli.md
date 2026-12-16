# hdf5

Run `hdf5 help COMMAND` for flags. Use absolute paths. `--json` switches
structured output from YAML to JSON. Exit codes: 0 success, 1 mismatch,
2 usage or operational failure.

JSON output represents non-finite floating-point values as `"NaN"`,
`"Infinity"` and `"-Infinity"`, including inside arrays and records.
Finite values stay numeric.

- `dump FILE [PATH] [--depth N] [--limit 10] [--attributes-only]`:
  inline small numeric/string arrays. Attributes use `_` in YAML and `@`
  in JSON. Leading occurrences of the prefix in native names double.
  Datasets with attributes use `value`.
- `tree FILE [PATH] [--depth N] [--attributes] [--fields] [--storage]`:
  display groups, `@attributes`, `.fields`, hard aliases (`=>`) and
  symbolic links (`->`). Both `tree` and `create --dry-run --tree` show
  the root as `/` and group names without trailing slashes.
  External targets are never opened.
- `info FILE [PATH] [--recursive]`: file totals or physical object metadata
  including [dataset axes](#dataset-axes).
- `axes FILE PATH [--json]`: show dimensions and attached coordinate scales.
- `read FILE PATH [--slice '0:10:2,:'] [--field a,b] [--format csv]`:
  zero-based start:stop:step per axis, excluding stop. Integer indices
  preserve rank. Select attributes with `/@name` or `/dataset/@name`.
  CSV accepts scalars, vectors, matrices and vectors of flat records.
  Use slices for large data: a selection has a 64 MiB read budget and
  a one-million-element presentation limit.
- `version`: report Go and build information.
- `plot FILE PATH`: draw a [terminal plot](#terminal-plots).
- `table FILE PATH`: display a [terminal table](#terminal-tables).
- `shell FILE [--cd PATH]`: start a [read-only shell](#interactive-shell).
- `verify FILE`: decode all locally stored datasets and attributes, checking
  checksums where present. Does not follow external links.
- `stats FILE PATH`: finite count, non-finite count (`missing`), minimum,
  maximum, mean and population standard deviation, calculated as float64.
- `diff BEFORE AFTER [--storage] [--values] [--ignore-dimensions]`:
  compare object paths, links, types, shapes and attributes. Storage and
  dataset contents are opt-in. Value comparison requires dimensions.
  Corresponding NaNs compare equal, including in records and attributes.

## Dataset axes

`hdf5 axes FILE PATH` (shell: `axes PATH`) lists each zero-based dimension,
its label and length, and one row per attached HDF5 dimension scale in
attachment order. Unattached dimensions show `-` for missing metadata.
The command reports actual HDF5 associations, not plot-specific inferred
coordinates. Scalars and null dataspaces have no axes.

`axes --json` returns `path`, `dtype`, `shape` and `axes`. Dataset `info`
includes the same `axes` sequence in YAML or JSON. Example entry:

```yaml
axis: 0
label: time
dataset: /time
dtype: float64
length: 120
units: s
min: 0
max: 59.5
step: 0.5
```

`length` is the data dimension's extent. `scale_shape` records a differing
scale shape. Both commands scan numeric coordinate vectors in bounded
blocks, without reading the measurement payload. `min` and `max` use finite
coordinates. `step` is the signed difference between consecutive values,
allowing for floating-point rounding. Uneven spacing gives `step: variable`
with `step_min` and `step_max`. Missing or non-finite coordinates or fewer
than two points leave spacing unspecified. Recursive `info` summarizes each
shared coordinate vector once per invocation.

## Interactive shell

`hdf5 shell FILE [--cd PATH]` opens a snapshot at `/` or the specified
group. The shell starts directly at the filename and group prompt. Inside
the shell, omit the filename and use relative or absolute HDF5 paths.

```console
$ hdf5 shell testdata/tup-boundary.hd5
tup-boundary.hd5:/> cd pda
tup-boundary.hd5:/pda> lw
channel_1  float64[129]
scan       float64[129, 2]
tup-boundary.hd5:/pda> la scan
tup-boundary.hd5:/pda> axes scan
tup-boundary.hd5:/pda> read scan/@units
tup-boundary.hd5:/pda> table scan --slice '124:129:2,:'
tup-boundary.hd5:/pda> plot channel_1
tup-boundary.hd5:/pda> stat scan
tup-boundary.hd5:/pda> exit
```

| Commands | Behavior |
| --- | --- |
| `pwd`, `cd [PATH]` | Print or change group. `cd` returns to `/`, `cd ..` goes up, `cd -` swaps with the previous group. |
| `ls [PATH]`, `lw [PATH]`, `la [PATH]` | List names, show types and dimensions, or include attributes. |
| `find PATTERN` | Match a glob against descendant names, or relative paths if the pattern contains `/`. |
| `tree`, `info`, `dump`, `attrs` | Optional path defaults to the current group. `attrs` shows only the object's attributes. |
| `fields PATH`, `read PATH` | Inspect compound fields or read values. Use `PATH/@name` for attributes. |
| `axes PATH` | Show dimension labels, coordinate datasets, types, lengths, units, ranges and spacing. |
| `head PATH [N]`, `tail PATH [N]` | First or last N rows as a table (default 10). |
| `table PATH`, `plot PATH`, `stat PATH` | Use the standalone flags. `stats` also works inside the shell. |
| `file`, `open FILE`, `reload` | Summarize, switch to a file's root, or refresh the snapshot, retaining the current group if available. |
| `schema`, `validate SCHEMA`, `verify`, `diff FILE` | Operate on the entire file. Comparison and schema filenames are local filesystem paths. |
| `help [COMMAND]`, `version`, `history`, `clear`, `exit` | Show usage, print version or session history, clear the terminal or quit. |

Tab completes commands, paths, attributes, fields and flags. Quote names
containing spaces or escape spaces with `\`. Up/Down and Ctrl+R recall
session history. Ctrl+C cancels input or interrupts ongoing reads; Ctrl+D
exits. No history is saved to disk. Use `--json` on individual structured
commands. Input is parsed as arguments, without OS command execution.

Piped input runs one command per line without a prompt or greeting. Errors
stop the script and report the line number. Interactive errors return to
the prompt. Use a filename for `validate` because stdin carries commands.

```sh
hdf5 shell testdata/tis-mrm.hd5 --cd /ms/function/1/channels <<'EOF'
fields definition
table definition --field ordinal,product_mz
stat intensity
EOF
```

## Terminal tables

```text
hdf5 table FILE PATH [--field NAME,...] [--slice EXPR] [--limit N | --all]
    [--types] [--width N] [--color auto|always|never] [--ascii]
```

```sh
hdf5 table testdata/tis-mrm.hd5 /ms/function/1/channels/definition --field product_mz,ordinal
hdf5 table testdata/tis-profile.hd5 /ms/events --types
hdf5 table testdata/tup-boundary.hd5 /pda/scan --slice '0:129:2,:' --limit 6
```

Each row represents a compound record, vector element, matrix row or the
same index across a group's equal-length vectors. Use `--field` to select
and order record fields or direct group members. Matrix columns use their
original indices. `--slice` follows `read` syntax and preserves row numbers.

The preview fits the terminal (fallback 80×24), reading the first and last
rows when the selection exceeds the available lines or `--limit`. Zero
restores automatic width or row count. The footer counts selected rows and
fields, including hidden columns. Wide records prioritize text columns;
`--all` disables clipping and shows the complete selection within the read
and presentation limits (64 MiB per read, 1,048,576 cells). Use `--slice`
for larger selections.

`--types` adds a datatype row. RFC 3339 timestamps with a common date and
offset in the displayed rows share a footer label. Empty strings stay blank
and numeric values such as `-1` remain visible. Color defaults to `auto`
as for `plot`. `--ascii` disables color and replaces non-ASCII characters.
Use `read --json` or `read --format csv` for machine-readable values.

## Terminal plots

```text
hdf5 plot FILE PATH [--slice EXPR] [--width N] [--height N]
    [--scale linear|log|sqrt] [--reduce max|mean|min]
    [--color auto|always|never] [--ascii] [--x PATH] [--y PATH]
```

```sh
hdf5 plot testdata/tup-boundary.hd5 /pda/scan
hdf5 plot testdata/tup-boundary.hd5 /pda/scan --slice '0:129:2,0'
hdf5 plot testdata/tis-profile.hd5 /ms/function/1/continuum --slice '1,:'
```

Use `read` slice syntax. One varying dimension draws a bar chart; two draw
a heatmap with columns along x and rows down y. Slice larger arrays first.
Bins group consecutive indices. The first attached dimension scale supplies
tick values, otherwise indices are used. `--x` and `--y` override coordinates
with absolute paths to numeric vectors matching the **unsliced** dimensions.

- A `sample_rate_hz` attribute converts sample indices to elapsed minutes.
  PDA matrices with `wavelength_nm` show time horizontally and wavelength
  vertically. Select a row for a spectrum or a column for a chromatogram.
- Packed `continuum` groups accept `scan,sample` selections. Selected scans
  must share a grid, length and encoding (float32 or uint16). The plot uses
  retention time in seconds and m/z when the axis length matches, otherwise
  sample indices. Select at most 1,048,576 scans at once.

The reader streams bounded blocks, skips non-finite values and reduces each
bin to its maximum by default. `Max` reports the original peak and coordinates
even with `mean` or `min`. The display maps the reduced range to 0–1 before
applying linear, square root or log contrast (`log(1+999x)/log(1000)`).
Nonnegative heatmaps and PDA heatmaps default to log; other plots use linear.

Width and height limit the plot area in terminal cells (0 fits the terminal,
80×24 fallback including labels). Colored heatmaps use two pixels per row.
Auto color uses the fixed Inferno gradient on terminals, adapting to advertised
color depth. Pipes, `TERM=dumb` and `NO_COLOR` disable auto color. `--ascii`
uses plain characters without color. Output is text only.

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

## Creation

`check SCHEMA --creation` reports unresolved inputs. `create SCHEMA OUTPUT`
resolves required names and paths selected by user inputs, checks the plan,
writes a fresh staging file, validates it, then publishes it. Overwriting
requires `--force`. Use `--dry-run` or `--dry-run --tree` to inspect the
plan without writing. Final file validation runs only on an actual write.

```yaml
# schema.yaml
kind: group
required: [data]
properties:
  data:
    dtype: float32
    shape: [N, C]
    storage: {chunks: [128, C], unlimited: [N]}
    attributes:
      required: [units]
      properties:
        units: {dtype: string, shape: [], default: counts}
```

```sh
hdf5 create schema.yaml empty.h5 --dim N=0 --dim C=3
hdf5 create schema.yaml sample.h5 --set '/data=[[1,2],[3,4]]'
hdf5 schema sample.h5 --storage --defaults | hdf5 create - copy.h5
```

The last command initializes the structure; it does not copy array data.
`--inputs FILE` accepts the following sections, all optional:

```yaml
dimensions:
  B: 128
  /function/1: {N: 0, C: 3}
groups: [/events]
shapes:
  /pressure: [600]
values:
  /@name: Example
  /pressure/@rate: 10
  /function/1/definition: [{ordinal: 1}, {ordinal: 2}, {ordinal: 3}]
files:
  /method: method.yaml
  /channel: {path: traces.bin, shape: [100], offset: 8, stride: 64}
```

Each path must match a concrete property or a single creation pattern in
your schema. Boolean pattern rules constrain validation without supplying
a creation definition. Dry runs check the resolved chunk dimensions
against the dataset extents. Include mandatory attributes unless supplied by `const` or
`default`. Scalar and rectangular YAML values infer dimensions within
the declaring scope. Wildcards are independent. `--dim N=3` supplies a
global fallback; scoped entries override it. Repeat `--group /events`,
`--shape /matrix=3,2`, `--set '/@name=Example'` and `--file /method=FILE`
to select or override entries. Values use YAML syntax; quote numeric
strings inside the argument. Binary files supply packed file-order rows
for fixed datasets. Paths in the document are relative to that document;
flag paths are relative to the working directory. Offset and stride are
bytes. Contiguous vectors infer their length from the remaining bytes.
