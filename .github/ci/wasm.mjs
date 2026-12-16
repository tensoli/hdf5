import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import h5wasm from 'h5wasm/node';

await h5wasm.ready;
const temp = process.env.RUNNER_TEMP;
const output = join(temp, 'matrix.h5');
const source = join(temp, 'rows.bin');
// One full chunk and a partial final row. The largest dimension needs two bytes.
const values = Float64Array.from({ length: 65 * 394 }, (_, i) => i / 4);
writeFileSync(source, values);
execFileSync(join(temp, 'hdf5'), ['create', '-', output, '--file', `/matrix=${source}`], {
  input: `kind: group
required: [matrix]
properties:
  matrix:
    dtype: float64
    shape: [65, 394]
    storage: {chunks: [64, 394], shuffle: true, deflate: 4}
`,
});

function check(path, verify) {
  const file = new h5wasm.File(path, 'r');
  try {
    verify(file);
  } finally {
    file.close();
  }
}

check(output, file => {
  const matrix = file.get('matrix');
  assert.deepEqual(matrix.shape, [65, 394]);
  assert.deepEqual(matrix.value, values);
});

let datasets = 0;
function inspect(group) {
  for (const key of group.keys()) {
    const child = group.get(key);
    if (child instanceof h5wasm.Group) {
      inspect(child);
    } else {
      assert(child instanceof h5wasm.Dataset, key);
      assert(Array.isArray(child.shape), child.path);
      datasets++;
    }
  }
}
for (const name of readdirSync('testdata').filter(name => name.endsWith('.hd5'))) {
  check(join('testdata', name), inspect);
}
assert.equal(datasets, 127);
console.log(`Opened ${datasets} fixture datasets and verified ${values.length} generated values.`);
