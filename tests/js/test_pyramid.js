const { test } = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const ids = require('../../web/static/map-route-v1.json');
const pyramid = import('../../web/static/collaborative-pyramid.mjs');
const grid = import('../../web/static/collaborative-grid.mjs');
const three = import('../../web/static/vendor/three.module.min.mjs');
const plan = import('../../scripts/collaborative_plan.mjs').then(m => m.planRoute());

test('all nine course legs and ten stations retain native fine coverage and parent tiles', async () => {
  const { cell, atCell } = await grid;
  const { sites, midpoints, tiles } = await plan;
  const { hierarchy } = await pyramid;
  const index = hierarchy(ids);
  assert.deepEqual(tiles.map(t => t.id).sort(), ids);
  const {default: legs} = await import('../../web/static/collaborative-path.mjs');
  const order = [1,2,3,4,6,5,7,8,9,10];
  for (let i=1;i<order.length;i++) {
    const leg = legs[`${order[i-1]}-${order[i]}`];
    assert.deepEqual(leg[0],sites[i-1]);
    assert.deepEqual(leg.at(-1),sites[i]);
    for (const p of leg) assert.ok(index.has(atCell(3,...cell(...p))), `missing terrain at ${p}`);
  }
  for (const p of [...sites, ...midpoints]) {
    const fine = index.get(atCell(3, ...cell(...p)));
    assert.ok(fine);
    assert.equal(index.get(index.get(fine.parentId).parentId).level, 1);
  }
  for (const b of index.values()) {
    const [w,s,e,n] = b.bbox;
    const metres = Math.max((e-w)*Math.cos(s*Math.PI/180),n-s)*111320;
    if (b.level === 1) assert.ok(metres / b.pixels <= 100);
    else {
      const spacing = metres / b.pixels;
      assert.ok(spacing >= 47 && spacing <= 50, `${b.id}: imagery ${spacing} m/px`);
    }
    if (b.level === 3) assert.equal(b.pixels * 2, index.get(b.parentId).pixels);
    assert.ok(metres / (b.samples-1) <= [0,200,90,30][b.level]);
    if (!b.parentId) continue;
    const parent = index.get(b.parentId);
    assert.ok(b.c0 >= parent.c0 && b.c1 <= parent.c1 && b.r0 >= parent.r0 && b.r1 <= parent.r1);
  }
});

test('a narrow interior ridge retains its surveyed elevation', async () => {
  const { meshTile } = await pyramid;
  const { HEIGHT_SCALE } = await import('../../web/static/collaborative-terrain.mjs');
  const { MeshStandardMaterial } = await three;
  const b = (await grid).region('3/131/98');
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
  const { WORLD_W, WORLD_D } = await import('../../web/static/collaborative-terrain.mjs');
  const { PerspectiveCamera, Vector3 } = await three;
  const [c,r] = cell(lon,lat);
  const focus = new Vector3((c/across-0.5)*WORLD_W,0.16,(r/down-0.5)*WORLD_D);
  const camera = new PerspectiveCamera(35,aspect,0.025,160);
  const { selection, hierarchy } = await pyramid;
  const index = hierarchy(ids);
  function view(distance, mobile, previous=0, offset=0, tilt=.85) {
    const target = focus.clone();
    target.x += offset;
    camera.position.copy(target).add(new Vector3().setFromSphericalCoords(distance,tilt,.083));
    camera.lookAt(target);
    return selection(index,camera,distance,mobile,previous,5/11,target).batch;
  }
  return {view,index,camera,focus};
}

test('pitching down to the horizon keeps the focus survey even with a missing neighbour', async () => {
  for (const mobile of [true,false]) {
    const {view,index} = await scene(114.2544,31.83,mobile ? 0.86 : 1.2);
    const centre = index.get('3/131/98');
    for (const pitch of [.12,.38,.85,1.1,Math.PI*.38]) {
      const batch = view(.16,mobile,3,0,pitch);
      assert.equal(batch[0],centre);
      assert.ok(batch.length <= (mobile ? 20 : 28));
      assert.ok(batch.filter(b=>b.level===3).length <= (mobile ? 9 : 12));
      if (pitch>1) assert.ok(batch.some(b=>b.level<3));
    }
    index.delete('3/132/98');
    const partial=view(.16,mobile,3);
    assert.ok(partial.includes(centre));
    assert.ok(partial.includes(index.get('2/66/49')));
    assert.equal(view(.42,mobile)[0].level,2);
    assert.deepEqual(view(24,mobile),[]);
  }
});

test('manual limits keep the camera, cap every tile and fall back to covered data', async () => {
  const {view,index,camera,focus} = await scene(114.2544,31.83,.88);
  const {selection} = await pyramid;
  const pick = (limit, distance=.16, available) => {
    view(distance,true);
    return selection(index,camera,distance,true,3,3/11,focus,available,null,limit).batch;
  };
  assert.deepEqual(pick(0),[]);
  for (const n of [1,2,3]) {
    const tiles = pick(n);
    assert.equal(tiles[0].level,n);
    assert.ok(tiles.every(t=>t.level<=n));
  }
  assert.equal(pick(null,.6)[0].level,2);
  assert.equal(pick(3,.6)[0].level,3);
  assert.equal(pick(3,.6,t=>t.level<3)[0].level,2);
  assert.deepEqual(pick(3,24),[]);
});

test('low-angle mobile views spend fine meshes on the foreground, not the horizon', async () => {
  const {view} = await scene(114.2544,31.83,.88);
  const batch = view(.16,true,3,0,Math.PI*.38);
  const near = batch.filter(b=>b.level===3);
  assert.equal(near.length,4);
  assert.ok(batch.some(b=>b.level===2));
  assert.ok(batch.some(b=>b.level===1));
  assert.equal(near[0].id,'3/131/98');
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

test('switching the overview texture keeps the settled terrain without rebuilding it', async () => {
  const {streamPyramid} = await pyramid;
  const {Group} = await three;
  const {view,camera,focus} = await scene(104.6,35.0);
  const stage = {dataset:{}};
  const stream = streamPyramid(ids,{mesh:{visible:true}},new Group(),stage,{},true);
  view(24,true);
  for (const cloud of [true,false,true]) {
    for (let frame=0;frame<6;frame++) {
      assert.equal(stream.update(camera,focus,24,.06,cloud,false),false);
    }
    assert.equal(stage.dataset.levels,'0');
    assert.equal(stream.needsFrame,false);
  }
  stream.dispose();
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

test('a slow or failed edge does not hold the focal DEM hostage', async t => {
  const {streamPyramid} = await pyramid;
  const {region} = await grid;
  const {MeshStandardMaterial,Group} = await three;
  const {view,camera,focus} = await scene(114.2544,31.83);
  const surface = new Group();
  surface.scale.y = 5/11;
  const base = {mesh:{visible:true},reliefMat:new MeshStandardMaterial()};
  const stage = {dataset:{}};
  const stream = streamPyramid(ids,base,surface,stage,{},false);
  const gate = Promise.withResolvers();
  const old = globalThis.fetch;
  const blocked = '3/132/98';
  const requested = new Set();
  globalThis.fetch = async path => {
    const id = path.split('route-v1/')[1].split('.')[0];
    requested.add(id);
    if (id===blocked) { await gate.promise; return new Response(null,{status:404}); }
    const {samples,level} = region(id);
    const data = new Uint16Array(samples*samples+4);
    data[0]=data[1]=samples;
    data.fill(level*100,4);
    return new Response(data);
  };
  t.after(()=>{gate.resolve();globalThis.fetch=old;stream.dispose();base.reliefMat.dispose()});
  view(.16,false);
  async function advance() {
    for(let j=0;j<18;j++) {
      stream.update(camera,focus,.16,.06,false,false);
      await new Promise(resolve=>setImmediate(resolve));
    }
  }
  await advance();
  assert.ok(requested.has(blocked));
  const {HEIGHT_SCALE} = await import('../../web/static/collaborative-terrain.mjs');
  const near = ()=>Math.round((stream.heightAt(focus.x,focus.z,0)-.14)/HEIGHT_SCALE);
  assert.equal(near(),300);
  assert.notEqual(stage.dataset.settled,'true');
  gate.resolve();
  await advance();
  assert.equal(stage.dataset.settled,'true');
  assert.equal(near(),300);
  assert.ok(requested.has('2/66/49'));
  assert.equal(stage.dataset.levels,'2,3');
  assert.equal(stream.needsFrame,false,'a failed neighbour must not keep the animation loop alive');
});

test('turning through uncovered terrain keeps drawing the resident survey without fetching until release', async t => {
  const {streamPyramid} = await pyramid;
  const {region} = await grid;
  const {MeshStandardMaterial,Group,PlaneGeometry,Mesh} = await three;
  const {view,camera,focus} = await scene(114.2544,31.83,.88);
  const surface = new Group();
  surface.scale.y = 5/11;
  const geometry = new PlaneGeometry(24,17,639,447);
  const base = {mesh:new Mesh(geometry),geometry,cols:640,rows:448,
    heights:new Float32Array(640*448).fill(.14),reliefMat:new MeshStandardMaterial()};
  const stage = {dataset:{}};
  const stream = streamPyramid(ids,base,surface,stage,{},true);
  const old = globalThis.fetch;
  let requests = 0;
  globalThis.fetch = async path => {
    requests++;
    const {samples} = region(path.split('route-v1/')[1].split('.')[0]);
    const data = new Uint16Array(samples*samples+4);
    data[0]=data[1]=samples;
    data.fill(500,4);
    return new Response(data);
  };
  t.after(()=>{globalThis.fetch=old;stream.dispose();geometry.dispose();base.mesh.material.dispose();base.reliefMat.dispose()});
  async function tick(held) {
    stream.update(camera,focus,.16,.06,false,false,held);
    await new Promise(resolve=>setImmediate(resolve));
  }
  view(.16,true,0,0,.12);
  for (let i=0;i<24;i++) await tick(false);
  assert.equal(stage.dataset.settled,'true');
  const height = stream.heightAt(focus.x,focus.z,0);
  const initial = requests;
  const near = surface.children.slice();
  const original = near[0].geometry;
  stream.setOrbit(true);
  assert.notEqual(near[0].geometry,original);
  for (let i=0;i<=12;i++) {
    camera.position.setFromSphericalCoords(.16,1.19,i*Math.PI/6).add(focus);
    camera.lookAt(focus);
    await tick(true);
    assert.equal(stream.waitingForCoverage,false);
    assert.equal(requests,initial);
    assert.equal(stream.heightAt(focus.x,focus.z,0),height);
    assert.ok(near.every(m=>surface.children.includes(m)));
  }
  assert.ok(base.mesh.visible && base.mesh.geometry.drawRange.count>0);
  stream.setOrbit(false);
  for (let i=0;i<30;i++) await tick(false);
  assert.ok(requests>initial);
  assert.equal(stage.dataset.settled,'true');
  assert.equal(stage.dataset.level,'3');
  assert.equal(stream.heightAt(focus.x,focus.z,0),height);
  assert.ok(surface.children.includes(near[0]));
  assert.equal(near[0].geometry,original);
  assert.ok(surface.children.some(m=>Number.isFinite(m.geometry.drawRange.count)), 'distant mesh stayed full density');
});

test('fine terrain cuts its parent and meets the parent edge without flattening the interior', async () => {
  const {assemble} = await import('../../web/static/collaborative-lod.mjs');
  const {meshTile} = await pyramid;
  const {region,down} = await grid;
  const {MeshStandardMaterial} = await three;
  const base = {mesh:{visible:true},reliefMat:new MeshStandardMaterial()};
  function make(id,high) {
    const b=region(id), n=b.samples;
    const data=new Uint16Array(n*n+4);
    data[0]=data[1]=n;
    for (let i=4;i<data.length;i++) data[i]=high+(i%17)*3;
    return meshTile(b,data.buffer,base);
  }
  for (const [a,b] of [['2/67/49','3/134/98'],['1/22/16','2/66/48']]) {
    const parent=make(a,100), child=make(b,900);
    const pair=new Map([[a,parent],[b,child]]);
    const original=parent.geometry.index.array.slice();
    const {samples:n,c1,r0,r1}=child.bounds;
    const interior=child.heights[(n*n-1)/2];
    const outside=child.heights[Math.floor(n/2)];
    assemble(pair,base,false);
    assert.deepEqual([...parent.geometry.index.array.slice(0,6)],[0,0,0,0,0,0]);
    assert.equal(child.heights[(n*n-1)/2],interior);
    assert.equal(child.heights[Math.floor(n/2)],outside,'outer edge must not be stitched to a hidden parent');
    for (let row=0;row<n;row++) {
      const i=(row+1)*n-1;
      const r=(1-child.geometry.attributes.uv.getY(i))*down;
      assert.ok(Math.abs(child.heights[i]-parent.sample(c1,r))<.00002,`${b} row ${row}`);
    }
    assert.ok(child.sample(c1,r0)<interior && child.sample(c1,r1)<interior);
    pair.delete(b);
    assemble(pair,base,false);
    assert.deepEqual(parent.geometry.index.array,original);
    parent.dispose();child.dispose();
  }
  base.reliefMat.dispose();
});

test('zooming out restores lit terrain even if the parent was stitched under a finer survey', async () => {
  const {assemble,orbitMesh} = await import('../../web/static/collaborative-lod.mjs');
  const {meshTile} = await pyramid;
  const {region} = await grid;
  const {MeshStandardMaterial,PlaneGeometry} = await three;
  const base = {geometry:new PlaneGeometry(24,17,639,447),cols:640,rows:448,
    heights:new Float32Array(640*448).fill(.14),mesh:{visible:true},reliefMat:new MeshStandardMaterial()};
  function tile(id) {
    const b = region(id), n = b.samples;
    const data = new Uint16Array(n*n+4);
    data[0]=data[1]=n;
    for (let i=4;i<data.length;i++) data[i]=500+(i%17)*7;
    return meshTile(b,data.buffer,base);
  }
  const parent = tile('2/66/49'), child = tile('3/132/98');
  const shown = new Map([[parent.bounds.id,parent],[child.bounds.id,child]]);
  assemble(shown,base,true);
  orbitMesh(parent,true);
  parent.update(false,false);
  assert.equal(parent.mesh.geometry.attributes.color.count,parent.heights.length);
  shown.delete(child.bounds.id);
  assemble(shown,base,true);
  orbitMesh(parent,false);
  const geometry = parent.mesh.geometry;
  const restored = geometry.attributes.normal.array.slice();
  geometry.computeVertexNormals();
  const fresh = geometry.attributes.normal.array;
  for (let i=0;i<fresh.length;i++) {
    assert.ok(Math.abs(restored[i]-fresh[i])<.00001,`wrong restored normal at component ${i}`);
  }
  parent.dispose(); child.dispose(); base.geometry.dispose(); base.reliefMat.dispose();
});

test('orbit strips preserve every rim post, exclude child footprints and restore the full survey', async () => {
  const {orbitMesh} = await import('../../web/static/collaborative-lod.mjs');
  const {coverPatch} = await import('../../web/static/collaborative-detail.mjs');
  const {PlaneGeometry,Mesh} = await three;
  for (const [width,height,level,cut] of [[639,447,0,24],[264,264,1,44],[208,208,2,104],[312,312,3,0]]) {
    const geometry = new PlaneGeometry(1,1,width,height);
    const mesh = new Mesh(geometry);
    const tile = {cols:width+1,rows:height+1,geometry,mesh,bounds:{level}};
    const rect = {c0:0,r0:0,c1:cut,r1:cut};
    for (const covered of [true,false]) {
      if (cut) coverPatch(geometry,tile.cols,rect,covered);
      orbitMesh(tile,true);
      const {index,drawRange} = mesh.geometry;
      assert.ok(drawRange.count <= index.count && drawRange.count < geometry.index.count*.3);
      const rim = new Set();
      let area = 0;
      for (let i=0;i<drawRange.count;i+=3) {
        const a=index.array[i], b=index.array[i+1], c=index.array[i+2];
        const ax=a%tile.cols, ay=Math.floor(a/tile.cols);
        const bx=b%tile.cols, by=Math.floor(b/tile.cols);
        const cx=c%tile.cols, cy=Math.floor(c/tile.cols);
        const twice=(by-ay)*(cx-ax)-(bx-ax)*(cy-ay);
        assert.ok(twice>0);
        if (covered) assert.ok(ax+bx+cx>=3*cut || ay+by+cy>=3*cut);
        area+=twice/2;
        rim.add(a);rim.add(b);rim.add(c);
      }
      assert.equal(area,width*height-(covered ? cut*cut : 0));
      for(let y=0;y<=height;y++) assert.ok(rim.has(y*tile.cols+width));
      if (covered) for(let x=0;x<cut;x++) assert.ok(rim.has(cut*tile.cols+x));
      orbitMesh(tile,false);
      assert.equal(mesh.geometry,geometry);
    }
    tile.orbit.dispose();geometry.dispose();mesh.material.dispose();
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

test('same-survey neighbours meet exactly without falling back to the overview at seams',
  { skip: !process.env.COLLABORATIVE_TEST_ROUTE_DIR }, async () => {
    const { hierarchy, meshTile } = await pyramid;
    const { atCell, cell } = await grid;
    const { MeshStandardMaterial } = await three;
    const index = hierarchy(ids);
    const base = { reliefMat:new MeshStandardMaterial() };
    function make(b) {
      const raw = readFileSync(join(process.env.COLLABORATIVE_TEST_ROUTE_DIR,'tiles/route-v1',b.id+'.bin'));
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
