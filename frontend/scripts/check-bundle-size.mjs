import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { gzipSync } from 'node:zlib';

const DIST_DIR = new URL('../dist', import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, '$1');
const BUDGET_GZIP_BYTES = 150 * 1024; // 150 KB gzip target from docs/FRONTEND.md §6

const indexHtml = readFileSync(join(DIST_DIR, 'index.html'), 'utf8');
const initialRefs = new Set();

const attrPattern = /(?:src|href)="\/(assets\/[^"]+)"/g;
for (const match of indexHtml.matchAll(attrPattern)) {
  initialRefs.add(match[1]);
}

if (initialRefs.size === 0) {
  console.error('Bundle check failed: dist/index.html references no /assets/ files.');
  process.exit(1);
}

function gzipByteLength(relPath) {
  const raw = readFileSync(join(DIST_DIR, relPath));
  const gz = gzipSync(raw, { level: 9 });
  return { rawBytes: raw.byteLength, gzipBytes: gz.byteLength };
}

function kb(bytes) {
  return `${(bytes / 1024).toFixed(2)} KB`;
}

let initialGzipTotal = 0;
console.log('\n[Bundle Budget] Login first-screen initial JS + CSS:');
for (const rel of initialRefs) {
  const { rawBytes, gzipBytes } = gzipByteLength(rel);
  initialGzipTotal += gzipBytes;
  console.log(`  - ${rel.padEnd(38)} raw ${kb(rawBytes).padStart(9)} | gzip ${kb(gzipBytes).padStart(8)}`);
}
console.log(
  `  => Total initial gzip: ${kb(initialGzipTotal)} / budget ${kb(BUDGET_GZIP_BYTES)}`,
);

if (initialGzipTotal > BUDGET_GZIP_BYTES) {
  console.error(
    `Bundle budget exceeded: ${kb(initialGzipTotal)} > ${kb(BUDGET_GZIP_BYTES)}`,
  );
  process.exit(1);
}

const allAssets = readdirSync(join(DIST_DIR, 'assets'))
  .map((name) => `assets/${name}`)
  .filter((rel) => !initialRefs.has(rel))
  .sort();

if (allAssets.length > 0) {
  console.log('\n[Bundle Budget] Lazy route & shared component increments:');
  for (const rel of allAssets) {
    const { rawBytes, gzipBytes } = gzipByteLength(rel);
    console.log(`  - ${rel.padEnd(38)} raw ${kb(rawBytes).padStart(9)} | gzip ${kb(gzipBytes).padStart(8)}`);
  }
}
console.log('');
