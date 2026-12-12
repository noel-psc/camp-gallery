const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');

const asset = name => readFileSync(join(__dirname, '../static/vendor', name));
const binary = name => Uint8Array.from(asset(name)).buffer;
const terrain = import('../static/hl-terrain.mjs');
const map = import('../static/hl-map-three.mjs');

test('station tiles render at the selected scale without shifting the centre', async () => {
  const { makeDetail, reliefScale } = await import('../static/hl-detail.mjs');
  const { parseDemBinary } = await terrain;
  for (let id = 1; id <= 10; id++) {
    const data = binary(`detail/${id}.bin`);
    const dem = parseDemBinary(data);
    const tile = makeDetail(data, 35, null);
    assert.equal(tile.elevation, dem.grid[100 * 221 + 110]);
    const vertices = tile.group.children[0].geometry.attributes.position;
    assert.equal(vertices.getZ(100 * 221 + 110), 0);
    assert.ok(asset(`detail/${id}.webp`).subarray(8, 12).equals(Buffer.from('WEBP')));
    tile.dispose();
  }
  assert.equal(reliefScale(11) / reliefScale(1), 11);
  assert.equal(reliefScale(5) / reliefScale(1), 5);
});

test('committed terrain matches offline generation and fallback at GPU precision', async () => {
  const { parseDemBinary, encodeTerrain, decodeTerrain, resolveTerrain } = await terrain;
  const dem = parseDemBinary(binary('hl-dem.bin'));
  const { features } = JSON.parse(asset('hl-region.geo.json'));
  const buf = binary('hl-terrain.bin');
  assert.ok(Buffer.from(encodeTerrain(dem, features)).equals(Buffer.from(buf)),
    'Regenerate with node scripts/generate-hl-terrain.mjs');
  const cached = decodeTerrain(buf, dem, features);
  const fallback = resolveTerrain(null, dem, features);
  for (const key of ['heightGrid', 'colorArray', 'minorCoords', 'midCoords', 'majorCoords']) {
    assert.ok(cached[key] instanceof Float32Array && cached[key].length > 0);
    assert.deepEqual(cached[key], fallback[key]);
  }
  assert.throws(() => decodeTerrain(buf.slice(0, -4), dem, features));
  assert.throws(() => decodeTerrain(buf, dem, []));
  dem.grid[0]++;
  assert.throws(() => decodeTerrain(buf, dem, features));
  dem.grid[0]--;
  new Uint8Array(buf)[buf.byteLength - 1] ^= 1;
  assert.throws(() => decodeTerrain(buf, dem, features));
});

test('relief softens isolated peaks without flattening plateaus or changing measured elevations', async () => {
  const { computeTerrain, WORLD_W } = await terrain;
  const grid = new Uint16Array(25).fill(1000);
  const heights = () => computeTerrain({ cols: 5, rows: 5, grid }, []).heightGrid;
  const low = heights();
  grid.fill(2000);
  const high = heights();
  const scale = (high[0] - low[0]) / WORLD_W * 1331;
  assert.ok(scale >= 10 && scale <= 12);
  assert.ok(high.every(y => y === high[0]));
  grid.fill(1000);
  grid[12] = 2000;
  const softened = heights();
  assert.ok(softened[12] < high[12] && softened[12] > softened[11]);
  assert.ok(softened[11] > low[11]);
  assert.equal(softened[7], softened[17]);
  assert.equal(softened[11], softened[13]);
  assert.equal(grid[12], 2000);
});

test('province tint respects polygon holes without changing elevations', async () => {
  const { computeTerrain } = await terrain;
  const dem = { cols: 3, rows: 3, grid: new Uint16Array(9).fill(1000) };
  const exterior = [[101,30], [117,30], [117,40], [101,40], [101,30]];
  const hole = [[109,34], [109,36], [110,36], [110,34], [109,34]];
  const { colorArray, heightGrid } = computeTerrain(dem, [{ properties: { core: true },
    geometry: { type: 'Polygon', coordinates: [exterior, hole] } }]);
  assert.notDeepEqual(colorArray.slice(0, 3), colorArray.slice(12, 15));
  assert.equal(heightGrid[0], heightGrid[4]);
});

test('label offsets never move anchors or route points; legs follow station numbers', async () => {
  const { readStations, buildCorridorLonLatPoints } = await map;
  const button = (stationNo, historyOrder, mapX, mapY) => ({
    dataset: { stationNo, historyOrder, mapX, mapY }, classList: { contains: () => false },
  });
  const stations = readStations([button(5, 9, 340, 255), button(6, 8, 230, 345), button(4, 7, 425, 470)]);
  const moved = readStations([button(4, 7, 425, 470), button(6, 8, 250, 295), button(5, 9, 340, 255)]);
  assert.deepEqual(stations.map(s => [s.labelDX, s.labelDY]), [[0, 0], [0, 0], [0, 0]]);
  assert.deepEqual([moved[1].labelDX, moved[1].labelDY], [20, -50]);
  const path = items => buildCorridorLonLatPoints(items).map(v => [v.x, v.y]);
  assert.deepEqual(path(moved), path(stations));
  assert.deepEqual(path(stations), [[106.30, 33.91], [105.92, 34.48], [105.75, 34.98],
    [105.73, 35.52], [105.98, 35.60], [106.21, 35.67]]);
  assert.deepEqual(path(readStations([button(4, 4), button(5, 5)])), [[106.30, 33.91], [106.21, 35.67]]);
});

function textureHarness(createTextureModes) {
  const calls = [];
  const pending = {};
  let state;
  const modes = createTextureModes(kind => new Promise((resolve, reject) => {
    calls.push(kind);
    pending[kind] = { resolve, reject };
  }), next => { state = next; });
  modes.start();
  return { modes, calls, pending, get state() { return state; } };
}

test('normal failure preserves cloud and retries only the missing texture', async () => {
  const h = textureHarness((await map).createTextureModes);
  assert.equal(h.state.mode, 'model');
  h.pending.cloud.resolve();
  await Promise.resolve();
  assert.deepEqual(h.state, { mode: 'cloud', cloud: 'ready', normal: 'loading' });
  h.pending.normal.reject();
  await Promise.resolve();
  assert.deepEqual(h.state, { mode: 'cloud', cloud: 'ready', normal: 'failed' });
  h.modes.retry();
  h.modes.retry();
  assert.deepEqual(h.calls, ['cloud', 'normal', 'normal']);
  h.pending.normal.resolve();
  await Promise.resolve();
  assert.equal(h.state.normal, 'ready');
});

test('cloud failure shows model; late retry never overrides manual model selection', async () => {
  const h = textureHarness((await map).createTextureModes);
  h.pending.normal.resolve();
  h.pending.cloud.reject();
  await Promise.resolve();
  assert.deepEqual(h.state, { mode: 'model', normal: 'ready', cloud: 'failed' });
  h.modes.select('cloud');
  h.modes.select('model');
  h.pending.cloud.resolve();
  await Promise.resolve();
  assert.deepEqual(h.state, { mode: 'model', normal: 'ready', cloud: 'ready' });
  h.modes.select('cloud');
  assert.equal(h.state.mode, 'cloud');
  assert.deepEqual(h.calls, ['cloud', 'normal', 'cloud']);
});
