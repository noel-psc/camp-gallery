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
    assert.ok(metres / b.pixels <= [0,100,30,30][b.level]);
    if (b.level === 3) assert.equal(b.pixels * 2, index.get(b.parentId).pixels);
    assert.ok(metres / (b.samples-1) <= [0,200,90,30][b.level]);
    if (!b.parentId) continue;
    const parent = index.get(b.parentId);
    assert.ok(b.c0 >= parent.c0 && b.c1 <= parent.c1 && b.r0 >= parent.r0 && b.r1 <= parent.r1);
  }
});

test('a narrow interior ridge retains its surveyed elevation', async () => {
  const { meshTile } = await pyramid;
  const { HEIGHT_SCALE } = await import('../static/hl-terrain.mjs');
  const { MeshStandardMaterial } = await three;
  const b = (await grid).region('3/135/98');
  const data = new Uint16Array(4+b.samples**2);
  data.set([b.samples,b.samples,0,1200]);
  data[4+(b.samples**2-1)/2] = 1200;
  const base = {reliefMat:new MeshStandardMaterial()};
  const tile = meshTile(b,data.buffer,base);
  const peak = tile.sample((b.c0+b.c1)/2,(b.r0+b.r1)/2);
  assert.ok(Math.abs((peak-.14)/HEIGHT_SCALE-1200)<.01);
  tile.dispose();
  base.reliefMat.dispose();
});
async function scene(lon, lat, aspect = 1.2) {
  const { cell, across, down } = await grid;
  const { WORLD_W, WORLD_D } = await import('../static/hl-terrain.mjs');
  const { PerspectiveCamera, Vector3 } = await three;
  const [c,r] = cell(lon,lat);
  const focus = new Vector3((c/across-0.5)*WORLD_W,0.16,(r/down-0.5)*WORLD_D);
  const camera = new PerspectiveCamera(35,aspect,0.025,160);
  const { selection, hierarchy } = await pyramid;
  const index = hierarchy(ids);
  function view(distance, mobile, previous=0, offset=0) {
    const target = focus.clone();
    target.x += offset;
    camera.position.copy(target).add(new Vector3(1.5,15.6,17.95).setLength(distance));
    camera.lookAt(target);
    return selection(index,camera,distance,mobile,previous,5/11).at(-1) || [];
  }
  return {view,index,camera,focus};
}

test('the whole viewport uses one survey and a missing edge tile downgrades the whole batch', async () => {
  for (const mobile of [true,false]) {
    const {view,index} = await scene(114.62,31.83,mobile ? 0.86 : 1.2);
    const fine = view(0.16,mobile);
    assert.ok(fine.length >= 4 && fine.every(b=>b.level===3));
    for (const distance of [0.159,0.161,0.16]) assert.deepEqual(view(distance,mobile,3),fine);
    const wide = view(0.42,mobile);
    assert.ok(wide.length && wide.every(b=>b.level===2));
    for (const x of [67,68]) for (const y of [48,49]) assert.ok(wide.includes(index.get(`2/${x}/${y}`)));
    index.delete('3/136/98');
    const missing = view(0.16,mobile,3);
    assert.ok(missing.length && missing.every(b=>b.level===2));
    assert.deepEqual(view(24,mobile),[]);
  }
});

test('a mountain moved to the edge retains the identical survey, including on mobile', async () => {
  const { Vector3 } = await three;
  const {view,camera,focus} = await scene(104.6,35.0);
  focus.y = 0.44;
  for (const mobile of [false,true]) {
    const original = view(2,mobile);
    assert.ok(original.length && original.every(b=>b.level===1));
    const mountain = new Vector3().copy(focus);
    const {cell,atCell} = await grid;
    const id = atCell(1,...cell(104.6,35.0));
    const tile = original.find(b=>b.id===id);
    assert.ok(tile);
    for (const offset of [0.2,0.4,0.65]) {
      const next = view(2,mobile,1,offset);
      const ndc = mountain.clone().project(camera);
      assert.ok(Math.abs(ndc.x)<1 && Math.abs(ndc.y)<1);
      if (offset===0.65) assert.ok(Math.abs(ndc.x)>0.8);
      assert.ok(next.includes(tile));
      assert.ok(next.every(b=>b.level===1));
    }
  }
});

test('dragging beyond the resident survey keeps the last complete terrain until the next one arrives', async t => {
  const {streamPyramid} = await pyramid;
  const {region} = await grid;
  const {MeshStandardMaterial, Group} = await three;
  const {view,camera,focus} = await scene(104.6,35.0);
  const surface = new Group();
  surface.scale.y = 5/11;
  const base = {mesh:{visible:true},reliefMat:new MeshStandardMaterial()};
  const stage = {dataset:{}};
  const stream = streamPyramid(ids,base,surface,stage,{},true);
  const original = globalThis.fetch;
  const gate = Promise.withResolvers();
  let delayed = false, requests = 0;
  globalThis.fetch = async path => {
    const {samples} = region(path.split('route-v1/')[1].split('.')[0]);
    const data = new Uint16Array(samples*samples+4);
    data[0] = data[1] = samples;
    data.fill(delayed ? 2400 : 1200,4);
    if (delayed) { requests++; await gate.promise; }
    return new Response(data);
  };
  t.after(() => {
    globalThis.fetch = original;
    gate.resolve();
    stream.dispose();
    base.reliefMat.dispose();
  });
  const tick = async dragging => {
    stream.update(camera,focus,1,.06,false,false,dragging);
    await new Promise(resolve => setImmediate(resolve));
  };
  view(1,true);
  for (let i=0;i<30 && stage.dataset.settled!=='true';i++) await tick(false);
  assert.equal(stage.dataset.level,'1');
  const first = stream.heightAt(focus.x,focus.z,0);
  delayed = true;
  focus.x += 3.5;
  view(1,true);
  for (let i=0;i<6;i++) {
    await tick(true);
    assert.equal(base.mesh.visible,false,'overview flashed while next survey was in flight');
    assert.ok(surface.children.some(mesh => mesh.visible));
  }
  assert.ok(requests>0,'the next window must load before pointer-up');
  assert.equal(stream.waitingForCoverage,true,'must not render a partial batch');
  gate.resolve();
  for (let i=0;i<30 && stream.heightAt(focus.x,focus.z,0)<=first;i++) await tick(true);
  assert.ok(stream.heightAt(focus.x,focus.z,0)>first,'new survey not shown during a held drag');
  assert.equal(stream.waitingForCoverage,false);
  assert.equal(base.mesh.visible,false);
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

test('same-survey neighbours meet exactly without falling back to the overview at seams',
  { skip: !process.env.HL_TEST_ROUTE_DIR }, async () => {
    const { hierarchy, meshTile } = await pyramid;
    const { atCell, cell } = await grid;
    const { MeshStandardMaterial } = await three;
    const index = hierarchy(ids);
    const base = { reliefMat:new MeshStandardMaterial() };
    function make(b) {
      const raw = readFileSync(join(process.env.HL_TEST_ROUTE_DIR,'tiles/route-v1',b.id+'.bin'));
      return meshTile(b,Uint8Array.from(raw).buffer,base);
    }
    for (const p of (await plan).midpoints) for (const level of [1,2,3]) {
      const b = index.get(atCell(level,...cell(...p)));
      const a = make(b);
      assert.ok(Number.isFinite(a.sample(...cell(...p))));
      for (const [dx,dy] of [[1,0],[0,1]]) {
        const other = index.get(`${level}/${b.x+dx}/${b.y+dy}`);
        if (!other) continue;
        const neighbour = make(other);
        const n = b.samples;
        for (let i=0;i<n;i++) {
          const left = dx ? i*n+n-1 : (n-1)*n+i;
          const right = dx ? i*n : i;
          assert.equal(a.heights[left],neighbour.heights[right]);
        }
        neighbour.dispose();
      }
      a.dispose();
    }
    base.reliefMat.dispose();
  });
