const { test } = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const ids = require('../static/hl-route-v1.json');
const pyramid = import('../static/hl-pyramid.mjs');
const grid = import('../static/hl-grid.mjs');
const three = import('../static/vendor/three.module.min.mjs');
const plan = import('../scripts/hl_plan.mjs').then(m => m.planRoute());

test('all nine course legs and ten stations retain native fine coverage and parent tiles', async () => {
  const { cell, atCell } = await grid;
  const { sites, midpoints, tiles } = await plan;
  const { hierarchy } = await pyramid;
  const index = hierarchy(ids);
  assert.deepEqual(tiles.map(t => t.id).sort(), ids);
  for (const p of [...sites, ...midpoints]) {
    const fine = index.get(atCell(3, ...cell(...p)));
    assert.ok(fine);
    assert.equal(index.get(index.get(fine.parentId).parentId).level, 1);
  }
  for (const b of index.values()) {
    const [w,s,e,n] = b.bbox;
    const metres = Math.max((e-w)*Math.cos(s*Math.PI/180),n-s)*111320;
    assert.ok(metres / b.pixels <= [0,100,30,10][b.level]);
    assert.ok(metres / (b.samples-1) <= [0,200,90,30][b.level]);
    if (!b.parentId) continue;
    const parent = index.get(b.parentId);
    assert.ok(b.c0 >= parent.c0 && b.c1 <= parent.c1 && b.r0 >= parent.r0 && b.r1 <= parent.r1);
  }
});

test('view selects the central tile first, keeps parents, covers both corridor widths and respects mobile limits', async () => {
  const { hierarchy, selection } = await pyramid;
  const { atCell, cell, across, down } = await grid;
  const { WORLD_W, WORLD_D } = await import('../static/hl-terrain.mjs');
  const { PerspectiveCamera, Vector3 } = await three;
  const camera = new PerspectiveCamera(35, 1.35, 0.025, 160);
  const index = hierarchy(ids);
  for (const [lon,lat] of (await plan).midpoints) {
    for (const [level, km, height] of [[3,5,0.4],[2,20,1.6],[1,40,4]]) {
      for (const sign of [-1,0,1]) {
        const [c,r] = cell(lon,lat+sign*km/111.32);
        const focus = new Vector3((c/across-0.5)*WORLD_W,0.3,(r/down-0.5)*WORLD_D);
        camera.position.copy(focus).add(new Vector3(0,height,0));
        camera.lookAt(focus);
        const chosen = selection(index,camera,focus,height,7);
        assert.ok(chosen.size <= 7);
        assert.ok(chosen.has(index.get(atCell(level,c,r))));
        for (const item of chosen) if (item.parentId) assert.ok(chosen.has(index.get(item.parentId)));
        assert.equal(selection(index,camera,focus,24,7).size,0);
      }
    }
  }
});

test('a mobile view over a four-way junction retains all intermediate photos and the fine centre', async () => {
  const { hierarchy, selection } = await pyramid;
  const { cell, across, down, atCell } = await grid;
  const { WORLD_W, WORLD_D } = await import('../static/hl-terrain.mjs');
  const { PerspectiveCamera, Vector3 } = await three;
  const [c,r] = cell(...(await plan).sites[0]);
  const focus = new Vector3((c/across-0.5)*WORLD_W,0.16,(r/down-0.5)*WORLD_D);
  const camera = new PerspectiveCamera(35,0.82,0.025,160);
  camera.position.copy(focus).add(new Vector3(1.5,15.6,17.95).setLength(0.42));
  camera.lookAt(focus);
  const index = hierarchy(ids);
  const chosen = selection(index,camera,focus,0.42,7);
  assert.ok(chosen.size <= 7);
  assert.ok(chosen.has(index.get(atCell(3,c,r))));
  for (const x of [c,c+1]) for (const y of [r,r-1]) assert.ok(chosen.has(index.get(atCell(2,x,y))));
});

test('small zoom reversals at Hejiachong retain the visible meshes until a real zoom out', async () => {
  const { hierarchy, selection } = await pyramid;
  const { cell, across, down } = await grid;
  const { WORLD_W, WORLD_D } = await import('../static/hl-terrain.mjs');
  const { PerspectiveCamera, Vector3 } = await three;
  const [c,r] = cell(...(await plan).sites[0]);
  const focus = new Vector3((c/across-0.5)*WORLD_W,0.16,(r/down-0.5)*WORLD_D);
  const camera = new PerspectiveCamera(35,1.3,0.025,160);
  const index = hierarchy(ids);
  for (const limit of [7,10]) {
    let visible;
    function move(distance) {
      camera.position.copy(focus).add(new Vector3(1.5,15.6,17.95).setLength(distance));
      camera.lookAt(focus);
      visible = selection(index,camera,focus,distance,limit,visible);
      return [...visible].map(b => b.id).sort();
    }
    const fine = move(0.755);
    assert.ok(fine.some(id => id.startsWith('3/')));
    for (const d of [0.765,0.755,0.765]) assert.deepEqual(move(d),fine);
    assert.ok(move(1.1).every(id => !id.startsWith('3/')));
    assert.deepEqual(move(24),[]);
  }
});

test('photo fades agree across both sides and all four corners during arrival and eviction', async () => {
  const { hierarchy, photoWeights } = await pyramid;
  const { Vector4 } = await three;
  const keys = ['2/67/48','2/68/48','2/67/49','2/68/49'];
  const loaded = new Map();
  const [nw,ne,sw,se] = [...hierarchy(keys).values()].map(bounds => {
    const tile = {bounds,blend:{value:1},edges:{value:new Vector4()},corners:{value:new Vector4()}};
    loaded.set(bounds.id,tile);
    return tile;
  });
  for (const fade of [0,0.3,1,0.6,null]) {
    if (fade === null) loaded.delete(ne.bounds.id);
    else ne.blend.value = fade;
    for (const tile of loaded.values()) photoWeights(tile,loaded);
    assert.equal(nw.edges.value.y,fade ?? 0);
    assert.equal(se.edges.value.w,fade ?? 0);
    assert.equal(sw.edges.value.w,1);
    assert.equal(sw.edges.value.y,1);
    assert.equal(sw.corners.value.w,fade ?? 0);
    assert.equal(nw.corners.value.y,sw.corners.value.w);
    assert.equal(se.corners.value.z,sw.corners.value.w);
    if (fade !== null) assert.equal(ne.corners.value.x,sw.corners.value.w);
  }
});

test('LRU cache protects recent hits without retaining excess downloads', async () => {
  const { TileCache } = await pyramid;
  const bytes = new ArrayBuffer(5);
  const cache = new TileCache(10);
  cache.put('a',bytes); cache.put('b',bytes);
  assert.equal(cache.get('a'),bytes);
  cache.put('c',bytes);
  assert.equal(cache.get('b'),undefined);
  cache.remove('a');
  assert.equal(cache.bytes,5);
  cache.put('huge',new ArrayBuffer(11));
  assert.equal(cache.get('c'),bytes);
});

test('three nested real meshes agree with their parent edges on every course leg',
  { skip: !process.env.HL_TEST_ROUTE_DIR }, async () => {
    const { hierarchy, meshTile } = await pyramid;
    const { atCell, cell, across, down } = await grid;
    const { MeshStandardMaterial } = await three;
    const { reliefHeights, parseDemBinary } = await import('../static/hl-terrain.mjs');
    const index = hierarchy(ids);
    const overview = readFileSync(join(__dirname,'../static/vendor/hl-dem.bin'));
    const root = {bounds:{c0:0,c1:across,r0:0,r1:down},cols:across+1,rows:down+1,
      heights:reliefHeights(parseDemBinary(Uint8Array.from(overview).buffer)), reliefMat:new MeshStandardMaterial()};
    for (const p of (await plan).midpoints) {
      let parent = root;
      const tiles = [];
      for (const level of [1,2,3]) {
        const b = index.get(atCell(level,...cell(...p)));
        const raw = readFileSync(join(process.env.HL_TEST_ROUTE_DIR,'tiles/route-v1',b.id+'.bin'));
        const tile = meshTile(b,parent,Uint8Array.from(raw).buffer,root);
        tiles.push(tile);
        tile.update(false, true);
        const start = tile.geometry.attributes.position.clone();
        tile.amount = 1;
        tile.update(false, true);
        const end = tile.geometry.attributes.position;
        for (let i=0; i<start.count; i++) {
          if (i<tile.cols || i>=start.count-tile.cols || i%tile.cols===0 || i%tile.cols===tile.cols-1) {
            assert.equal(start.getZ(i),end.getZ(i));
          }
        }
        const centre = (tile.rows*tile.cols-1)/2;
        assert.equal(end.getZ(centre),tile.heights[centre]);
        assert.ok(Number.isFinite(tile.sample(...cell(...p))));
        parent=tile;
      }
      for (const tile of tiles) tile.dispose();
    }
  });
