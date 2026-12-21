const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');

const asset = name => readFileSync(join(__dirname, '../../web/static/vendor', name));
const binary = name => Uint8Array.from(asset(name)).buffer;
const terrain = import('../../web/static/collaborative-terrain.mjs');
const map = import('../../web/static/collaborative-map-three.mjs');

test('tile fetch falls back on unavailable or corrupt remote data but not cancellation', async () => {
  const { stationAsset } = await import('../../web/static/collaborative-detail.mjs');
  const decode = async res => JSON.parse(await res.text());
  const local = 'data:application/json,1';
  const read = (url, signal = new AbortController().signal) => stationAsset(url, local, signal, decode);
  assert.equal(await read(null), 1);
  assert.equal(await read('data:application/json,2'), 2);
  assert.equal(await read('data:text/plain,invalid'), 1);
  assert.equal(await read('invalid://unavailable'), 1);
  await assert.rejects(read('data:application/json,2', AbortSignal.abort()), { name: 'AbortError' });
});

test('station patches match the overview at every edge and restore all triangles when zooming out', async () => {
  const { makeDetail, patchBounds, coverPatch, reliefScale } = await import('../../web/static/collaborative-detail.mjs');
  const THREE = await import('../../web/static/vendor/three.module.min.mjs');
  const { parseDemBinary, WORLD_W, WORLD_D } = await terrain;
  const { cols, rows } = parseDemBinary(binary('map-dem.bin'));
  const geometry = new THREE.PlaneGeometry(WORLD_W, WORLD_D, cols - 1, rows - 1);
  const { position } = geometry.attributes;
  geometry.setAttribute('color', new THREE.BufferAttribute(new Float32Array(position.count * 3), 3));
  for (let i = 0; i < position.count; i++) position.setZ(i, 0.2 + i % 13 * 0.01);
  const original = geometry.index.array.slice();
  const { readStations } = await map;
  const stations = readStations(Array.from({ length: 10 }, (_, i) => ({
    dataset: { stationNo: i + 1 }, classList: { contains: () => false },
  })));
  const patches = stations.map(s => patchBounds(s, cols, rows));
  for (const [i, a] of patches.entries()) for (const b of patches.slice(i+1)) {
    assert.ok(a.c1 <= b.c0 || b.c1 <= a.c0 || a.r1 <= b.r0 || b.r1 <= a.r0,
      `overlapping terrain at ${a.st.stationNo} and ${b.st.stationNo}`);
  }
  for (const b of patches) {
    const id = b.st.stationNo;
    const data = binary(`detail/${id}.bin`);
    const dem = parseDemBinary(data);
    const tile = makeDetail(data, b, { geometry, cols, rows, reliefMat: new THREE.MeshStandardMaterial() });
    assert.equal(tile.elevation, dem.grid[100 * 221 + 110]);
    const mesh = tile.group.children[0];
    const geo = mesh.geometry;
    const start = geo.attributes.position;
    const end = geo.morphAttributes.position[0];
    for (let i = 0; i < start.count; i++) {
      const { widthSegments: nx } = geo.parameters;
      if (i <= nx || i >= start.count - nx - 1 || i % (nx + 1) === 0 || i % (nx + 1) === nx) {
        assert.equal(start.getZ(i), end.getZ(i));
      }
    }
    const first = b.r0 * cols + b.c0;
    assert.equal(end.getX(0), position.getX(first));
    assert.equal(end.getY(0), position.getY(first));
    assert.equal(end.getZ(0), position.getZ(first));
    tile.update(1, 1, 'model', true);
    assert.ok(Math.abs(tile.heightAt(b.x, b.z) - (0.14 + tile.elevation * 11 * WORLD_W / 1331000)) < 0.05);
    assert.equal(tile.heightAt(b.x + 1, b.z), null);
    assert.ok(asset(`detail/${id}.webp`).subarray(8, 12).equals(Buffer.from('WEBP')));
    coverPatch(geometry, cols, b, true);
    assert.ok(geometry.index.array.slice((b.r0 * (cols - 1) + b.c0) * 6,
      (b.r0 * (cols - 1) + b.c0 + 1) * 6).every(x => x === 0));
    tile.dispose();
  }
  for (const b of patches) coverPatch(geometry, cols, b, false);
  assert.deepEqual(geometry.index.array, original);
  assert.equal(reliefScale(11) / reliefScale(1), 11);
  assert.equal(reliefScale(5) / reliefScale(1), 5);
});

test('committed terrain matches offline generation and fallback at GPU precision', async () => {
  const { parseDemBinary, encodeTerrain, decodeTerrain, resolveTerrain } = await terrain;
  const dem = parseDemBinary(binary('map-dem.bin'));
  const { features } = JSON.parse(asset('map-region.geo.json'));
  const buf = binary('map-terrain.bin');
  assert.ok(Buffer.from(encodeTerrain(dem, features)).equals(Buffer.from(buf)),
    'Regenerate with node scripts/generate-collaborative-terrain.mjs');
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

test('compact terrain restores core and non-core colours across partial mask words', async () => {
  const { encodeTerrain, decodeTerrain, sampleHypsometricRGB } = await terrain;
  const { Color } = await import('../../web/static/vendor/three.module.min.mjs');
  const grid = Uint16Array.from({length: 35}, (_,i) => [0, 649, 1850, 4500, 5113][i%5]);
  const dem = { cols: 7, rows: 5, grid };
  const features = [{properties:{core:true},geometry:{type:'Polygon',coordinates:[
    [[108,30],[117,30],[117,40],[108,40],[108,30]],
  ]}}];
  const {colorArray} = decodeTerrain(encodeTerrain(dem,features),dem,features);
  const color = new Color();
  for (let i=0;i<grid.length;i++) {
    sampleHypsometricRGB(grid[i],i%7>=3,color);
    assert.deepEqual(colorArray.subarray(i*3,i*3+3),Float32Array.from(color.toArray()));
  }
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
  const legs = path(stations);
  assert.ok(legs.some(([x,y]) => Math.hypot(x-105.74, y-34.58) < .03), 'missing Tianshui');
  assert.ok(legs.some(([x,y]) => Math.hypot(x-105.81, y-35.70) < .03), 'missing Xinglong');
  assert.deepEqual(path(readStations([button(4, 4), button(5, 5)])), [legs[0], legs.at(-1)]);
});

test('the route starts by Tiepu and ends in Yongping, not the old survey centres', async () => {
  const { readStations, buildCorridorLonLatPoints } = await map;
  const stations = readStations([1,2,3,4,6,5,7,8,9,10].map((stationNo,i) => ({
    dataset:{stationNo,historyOrder:i+1},classList:{contains:()=>false},
  })));
  const route = buildCorridorLonLatPoints(stations);
  const refs = [[114.303,31.817],[113.160,33.325],[110.416,33.870],[106.302,33.910],
    [105.723,35.520],[106.205,35.659],[107.234,35.331],[106.793,35.222],
    [108.754,36.560],[109.824,37.010]];
  let last = -1;
  for (const [i,[lon,lat]] of refs.entries()) {
    const station = stations[i];
    assert.ok(Math.hypot(station.lon-lon,station.lat-lat)<.01, station.stationNo);
    const next = route.findIndex(p => p.x === station.lon && p.y === station.lat);
    assert.ok(next > last, `missing or reversed station ${station.stationNo}`);
    last = next;
  }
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

test('elevation bands remain selected across late textures and retries', async () => {
  const h = textureHarness((await map).createTextureModes);
  h.modes.select('bands');
  assert.equal(h.state.mode, 'bands');
  h.pending.normal.resolve();
  h.pending.cloud.reject();
  await Promise.resolve();
  assert.equal(h.state.mode, 'bands');
  h.modes.retry();
  h.pending.cloud.resolve();
  await Promise.resolve();
  assert.deepEqual(h.state, { mode: 'bands', normal: 'ready', cloud: 'ready' });
  h.modes.select('model');
  assert.equal(h.state.mode, 'model');
  h.modes.select('cloud');
  assert.equal(h.state.mode, 'cloud');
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
