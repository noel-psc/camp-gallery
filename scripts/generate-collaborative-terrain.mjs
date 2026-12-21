import { readFileSync, writeFileSync } from 'node:fs';
import { parseDemBinary } from '../web/static/collaborative-grid.mjs';
import { encodeTerrain } from '../web/static/collaborative-terrain.mjs';

const asset = name => new URL(`../web/static/vendor/${name}`, import.meta.url);
const bytes = readFileSync(asset('map-dem.bin'));
const dem = parseDemBinary(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength));
const { features } = JSON.parse(readFileSync(asset('map-region.geo.json'), 'utf8'));
const output = asset('map-terrain.bin');
const data = Buffer.from(encodeTerrain(dem, features));
if (process.argv.includes('--check')) {
  if (!data.equals(readFileSync(output))) throw new Error('地形资源已过期，请运行 node scripts/generate-collaborative-terrain.mjs');
} else {
  writeFileSync(output, data);
}
console.log(`map-terrain.bin: ${dem.cols} × ${dem.rows}, ${data.length} bytes`);