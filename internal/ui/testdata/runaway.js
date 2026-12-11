// Allocates without bound: scripts_test.go proves node's capped heap stops it.
const kept = [];
for (;;) kept.push({ n: kept.length, pad: new Array(64).fill(kept.length) });
