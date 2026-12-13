import * as THREE from './vendor/three.module.min.mjs';
import { WORLD_W, WORLD_D, HEIGHT_SCALE, parseDemBinary, sampleFloatGrid, reliefHeights, sampleHypsometricRGB } from './hl-terrain.mjs?v=4';
import { across, down, atCell, region } from './hl-grid.mjs?v=1';
import { coverPatch } from './hl-detail.mjs?v=5';
import { readElevation, storeElevation } from './hl-elevation-cache.mjs?v=1';

const routeVersion = 'route-v1';

const smooth = THREE.MathUtils.smoothstep;
const stepX = WORLD_W / across, stepZ = WORLD_D / down;
const cutoffs = [0, 6.2, 2.1, 0.76];
const levels = ['基础底图', '全图区块', '沿线区块', '沿线精细区块'];

// A tile owns an integer rectangle in its parent's index buffer. Never hide
// those triangles before the replacement mesh exists, even on failed downloads.
export function childRect(b, parent) {
  const p = parent.bounds;
  const c = (parent.cols - 1) / (p.c1 - p.c0);
  const r = (parent.rows - 1) / (p.r1 - p.r0);
  return { c0: (b.c0-p.c0)*c, c1: (b.c1-p.c0)*c, r0: (b.r0-p.r0)*r, r1: (b.r1-p.r0)*r };
}

// Both sides of a seam must use the same weight, including at a four-way
// junction. A missing neighbour gradually exposes the next coarser survey.
export function photoWeights(tile, loaded) {
  const ids = tile.bounds.neighbours;
  const own = tile.blend.value;
  const weight = i => ids[i] ? loaded.get(ids[i])?.blend.value || 0 : own;
  const west = Math.min(own,weight(0)), east = Math.min(own,weight(1));
  const south = Math.min(own,weight(2)), north = Math.min(own,weight(3));
  tile.edges.value.set(west,east,south,north);
  tile.corners.value.set(Math.min(west,south,weight(4)),Math.min(east,south,weight(5)),
    Math.min(west,north,weight(6)),Math.min(east,north,weight(7)));
}

function shaderMaterial(source, lines, tile) {
  const mat = source.clone();
  mat.onBeforeCompile = shader => {
    shader.uniforms.isolines = lines;
    shader.vertexShader = 'varying float groundHeight;\n' + shader.vertexShader.replace('#include <morphtarget_vertex>',
      '#include <morphtarget_vertex>\ngroundHeight = transformed.z;');
    shader.fragmentShader = `uniform float isolines; varying float groundHeight;\n` + shader.fragmentShader.replace('#include <color_fragment>', `
      #include <color_fragment>
      float level = (groundHeight - 0.14) / ${250 * HEIGHT_SCALE};
      float band = clamp(fwidth(level), 0.001, 0.25);
      float contour = 1.0 - smoothstep(0.0, band, abs(fract(level+0.5)-0.5));
      diffuseColor.rgb = mix(diffuseColor.rgb, ${tile ? 'vec3(0.96,0.91,0.77)' : 'vec3(0.2,0.13,0.08)'}, 0.19 * isolines * contour);
    `);
    if (!tile) return;
    // Replay the parent's blend, not just its raw texture: an L3 edge may
    // meet L1 while the adjacent L2 download is still in flight.
    let uniforms = '', layers = '';
    for (let t = tile; t.bounds.level; t = t.parent) {
      const { level:i, c0,c1,r0,r1 } = t.bounds;
      shader.uniforms[`photo${i}`] = {value:t.texture};
      shader.uniforms[`frame${i}`] = {value:new THREE.Vector4(c0/across,1-r1/down,across/(c1-c0),down/(r1-r0))};
      shader.uniforms[`blend${i}`] = t.blend;
      shader.uniforms[`edges${i}`] = t.edges;
      shader.uniforms[`corners${i}`] = t.corners;
      uniforms += `uniform sampler2D photo${i}; uniform float blend${i}; uniform vec4 frame${i}, edges${i}, corners${i};\n`;
      layers = `{
        vec2 uv = (vMapUv - frame${i}.xy) * frame${i}.zw;
        float w = coverage(uv, blend${i}, edges${i}, corners${i});
        survey = mix(survey, texture2D(photo${i}, uv), w);
      }\n` + layers;
    }
    shader.fragmentShader = uniforms + `
      float coverage(vec2 uv, float centre, vec4 sides, vec4 corners) {
        vec2 halfTile = step(vec2(0.5), uv);
        vec2 interior = smoothstep(vec2(0.0), vec2(0.10), min(uv, 1.0 - uv));
        float sideX = mix(sides.x, sides.y, halfTile.x);
        float sideY = mix(sides.z, sides.w, halfTile.y);
        vec2 row = mix(corners.xy, corners.zw, halfTile.y);
        float corner = mix(row.x, row.y, halfTile.x);
        return mix(mix(corner, sideY, interior.x), mix(sideX, centre, interior.x), interior.y);
      }\n` + shader.fragmentShader.replace('#include <map_fragment>', `
      vec4 survey = texture2D(map, vMapUv);
      ${layers}
      diffuseColor *= survey;
    `);
  };
  mat.customProgramCacheKey = () => tile ? `route-photo-${tile.bounds.level}` : 'route-relief-1';
  return mat;
}

// Parent triangles use a SW–NE diagonal. Bilinear interpolation here would
// create hairline cracks over steep slopes, especially at 11x exaggeration.
function onTriangle(z, cols, rows, i, j) {
  const x = Math.min(Math.floor(i), cols-2), y = Math.min(Math.floor(j), rows-2);
  const f = i-x, g = j-y, a = y*cols+x;
  return f+g <= 1 ? z[a]*(1-f-g)+z[a+1]*f+z[a+cols]*g
    : z[a+cols+1]*(f+g-1)+z[a+1]*(1-g)+z[a+cols]*(1-f);
}

export function meshTile(b, parent, data, base) {
  const dem = parseDemBinary(data);
  if (dem.rows !== b.samples || dem.cols !== b.samples || data.byteLength !== b.samples**2*2+8) throw Error('图块尺寸不符');
  const rect = childRect(b, parent);
  // Nested 13/26/78 segments per overview cell. Resample the 11-interval
  // survey on L1 so every child edge includes each parent vertex.
  const nx = b.level === 1 ? (b.c1 - b.c0)*13 : b.samples-1;
  const ny = b.level === 1 ? (b.r1 - b.r0)*13 : b.samples-1;
  const geo = new THREE.PlaneGeometry(1, 1, nx, ny);
  const { position, uv } = geo.attributes;
  const source = reliefHeights(dem);
  const heights = b.level === 1 ? new Float32Array(position.count) : source;
  const colors = new Float32Array(heights.length*3);
  const color = new THREE.Color();
  const lo = new Float32Array(heights.length);
  for (let i = 0; i < heights.length; i++) {
    const col = i % (nx+1), row = Math.floor(i/(nx+1));
    const u = col/nx, v = row/ny;
    const x = (b.c0+u*(b.c1-b.c0))/across, z = (b.r0+v*(b.r1-b.r0))/down;
    lo[i] = onTriangle(parent.heights, parent.cols, parent.rows,
      rect.c0+u*(rect.c1-rect.c0), rect.r0+v*(rect.r1-rect.r0));
    const w = smooth(Math.min(col, nx-col, row, ny-row), 0, 4);
    const h = heights === source ? source[i] : sampleFloatGrid(source,dem.cols,dem.rows,u*(dem.cols-1),v*(dem.rows-1));
    heights[i] = lo[i] + (h-lo[i])*w;
    position.setXYZ(i, (x-0.5)*WORLD_W, (0.5-z)*WORLD_D, heights[i]);
    uv.setXY(i,x,1-z);
    sampleHypsometricRGB((h-0.14)/HEIGHT_SCALE, true, color);
    color.toArray(colors,i*3);
  }
  geo.setAttribute('color',new THREE.BufferAttribute(colors,3));
  geo.computeVertexNormals();
  // X/Z and lighting stay fixed. Only the height changes during the short
  // transition; steady-state draws need no morph textures or vertex fetches.
  geo.computeBoundingSphere();
  let displayed = 1;
  const lines = {value:0}, blend = {value:0};
  const relief = shaderMaterial(base.reliefMat,lines);
  const mesh = new THREE.Mesh(geo,relief);
  mesh.rotation.x = -Math.PI/2;
  mesh.receiveShadow = true;
  let photo;
  return {
    mesh, bounds:b, geometry:geo, heights, cols:nx+1, rows:ny+1, parent, rect,
    amount:0, blend, lines, texture:null,
    edges:{value:new THREE.Vector4()}, corners:{value:new THREE.Vector4()},
    setPhoto(texture) {
      this.texture = texture;
      texture.colorSpace = THREE.SRGBColorSpace;
      // Each fragment can sample three surveys plus the overview.
      texture.anisotropy = Math.min(4,base.satMat.map.anisotropy);
      photo = shaderMaterial(base.satMat,lines,this);
    },
    update(cloud, contours) {
      mesh.material = cloud ? photo || parent.mesh.material : relief;
      if (displayed !== this.amount) {
        displayed = this.amount;
        for (let i = 0; i < heights.length; i++) {
          position.array[3*i+2] = lo[i] + (heights[i]-lo[i])*displayed;
        }
        position.needsUpdate = true;
      }
      lines.value = contours ? 1 : 0;
    },
    sample(c,r) {
      const i = (c-b.c0)*nx/(b.c1-b.c0), j = (r-b.r0)*ny/(b.r1-b.r0);
      const y = onTriangle(heights,nx+1,ny+1,i,j);
      if (this.amount === 1) return y;
      return THREE.MathUtils.lerp(onTriangle(lo,nx+1,ny+1,i,j),y,this.amount);
    },
    dispose() { geo.dispose(); relief.dispose(); photo?.dispose(); this.texture?.dispose(); },
  };
}

export function hierarchy(ids) {
  const byId = new Map();
  for (const id of ids) {
    const b = region(id);
    b.parentId = b.level > 1 ? atCell(b.level-1,b.c0,b.r0) : null;
    b.neighbours = [[-1,0],[1,0],[0,1],[0,-1],[-1,1],[1,1],[-1,-1],[1,-1]].map(([x,y]) => {
      if ((x < 0 && !b.c0) || (x > 0 && b.c1 === across) ||
          (y < 0 && !b.r0) || (y > 0 && b.r1 === down)) return null;
      return `${b.level}/${b.x+x}/${b.y+y}`;
    });
    b.box = new THREE.Box3(new THREE.Vector3(b.c0*stepX-WORLD_W/2,0.14,b.r0*stepZ-WORLD_D/2),
      new THREE.Vector3(b.c1*stepX-WORLD_W/2,1.36,b.r1*stepZ-WORLD_D/2));
    byId.set(id,b);
  }
  return byId;
}

// Spend the budget on the centre of the view before its margins. The parent
// chain is pinned while any descendant is selected, including during a pan.
export function selection(index, camera, focus, distance, limit, previous = new Set()) {
  const wanted = new Set();
  // Enter at native thresholds, but keep the current resolution through small
  // zoom reversals. Apply the same threshold to adjacent tiles in that band.
  const thresholds = cutoffs.slice();
  for (const b of previous) thresholds[b.level] = cutoffs[b.level]*1.18;
  if (distance >= thresholds[1]) return wanted;
  camera.updateMatrixWorld();
  const frustum = new THREE.Frustum().setFromProjectionMatrix(
    new THREE.Matrix4().multiplyMatrices(camera.projectionMatrix,camera.matrixWorldInverse));
  const candidates = [];
  for (const b of index.values()) {
    if (distance >= thresholds[b.level]) continue;
    const d = b.box.distanceToPoint(focus);
    if (d > distance*1.2 || !frustum.intersectsBox(b.box)) continue;
    // Pin the finest centre first, then cover nearby quadrants before
    // refining one side at the expense of a neighbouring parent.
    const retention = previous.has(b) ? 0.045 : 0;
    candidates.push({ b, score:d === 0 ? -b.level : d/distance + b.level*0.08 - retention });
  }
  candidates.sort((a,b) => a.score-b.score);
  for (const {b} of candidates) {
    const chain = [];
    for (let p=b; p && !wanted.has(p); p=index.get(p.parentId)) chain.push(p);
    if (wanted.size + chain.length <= limit) for (const item of chain.reverse()) wanted.add(item);
    if (wanted.size >= limit) break;
  }
  return wanted;
}

// Cache encoded data rather than keeping WebGL allocations for offscreen tiles.
export class TileCache {
  constructor(maxBytes) {
    this.entries = new Map();
    this.bytes = 0;
    this.limit = maxBytes;
  }
  get(key) {
    const data = this.entries.get(key);
    if (data) { this.entries.delete(key); this.entries.set(key,data); }
    return data;
  }
  remove(key) {
    const data = this.entries.get(key);
    if (data) this.bytes -= data.byteLength;
    this.entries.delete(key);
  }
  put(key,data) {
    if (data.byteLength > this.limit || this.entries.has(key)) return;
    while (this.bytes + data.byteLength > this.limit) {
      const oldest = this.entries.keys().next().value;
      this.bytes -= this.entries.get(oldest).byteLength;
      this.entries.delete(oldest);
    }
    this.entries.set(key,data);
    this.bytes += data.byteLength;
  }
}

function neighbor(index, wanted) {
  // One adjacent tile, only after all visible requests have settled.
  for (const b of [...wanted].reverse()) {
    for (let i = 0; i < 4; i++) {
      const other = index.get(b.neighbours[i]);
      if (other && !wanted.has(other)) return other;
    }
  }
}

export function streamPyramid(ids, base, surface, stage, status, mobile) {
  const index = hierarchy(ids);
  const root = { bounds:{c0:0,c1:across,r0:0,r1:down}, ...base, amount:1, blend:{value:1} };
  const limit = mobile ? 7 : 10;
  const elevation = new TileCache((mobile ? 12 : 24) * 1024 * 1024);
  const photos = new TileCache((mobile ? 6 : 16) * 1024 * 1024);
  const loader = new THREE.TextureLoader();
  const loaded = new Map(), pending = new Map(), failed = new Map();
  const direction = new THREE.Quaternion();
  let wanted = new Set(), prefetch, elapsed = 0, lastMove = 0;
  let disposed = false, dirty = false, nextPump = 0, rescan = true;
  let lastX, lastZ, lastDistance, lastAspect;

  function unload(tile) {
    const p = tile.parent;
    coverPatch(p.geometry,p.cols,tile.rect,false);
    p.children--;
    p.mesh.visible = true;
    surface.remove(tile.mesh);
    tile.dispose();
    loaded.delete(tile.bounds.id);
    dirty = true;
  }
  function choose(camera, focus, distance) {
    const next = selection(index, camera, focus, distance, limit, wanted);
    if (next.size === wanted.size && [...next].every(b => wanted.has(b))) return;
    wanted = next;
    prefetch = neighbor(index,wanted);
    for (const {bounds,request} of pending.values()) {
      if (!wanted.has(bounds) && prefetch !== bounds) request.abort();
    }
  }

  async function download(b, ext, request) {
    const key = `${b.id}.${ext}`;
    const path = `${routeVersion}/${key}`;
    const dem = ext === 'bin';
    function valid(data) {
      if (!(data instanceof ArrayBuffer) || data.byteLength !== b.samples**2*2+8) return false;
      const header = new DataView(data);
      return header.getUint16(0,true) === b.samples && header.getUint16(2,true) === b.samples;
    }
    let timer;
    try {
      if (dem) {
        const saved = await readElevation(path);
        if (disposed || request.signal.aborted) return;
        if (valid(saved)) {
          elevation.put(key,saved);
          return;
        }
      }
      timer = setTimeout(() => request.abort(), 9000);
      const response = await fetch(`/hl-tiles/${path}`, {signal:request.signal, credentials:'omit'});
      if (!response.ok) throw Error('地图资源未就绪');
      const data = await response.arrayBuffer();
      if (!disposed && !request.signal.aborted) {
        if (!data.byteLength || data.byteLength > 2048*1024) throw Error('图块大小异常');
        if (dem) {
          if (!valid(data)) throw Error('高程网格尺寸异常');
          elevation.put(key,data);
          void storeElevation(path,data);
        } else photos.put(key,data);
      }
    } catch {
      if (!disposed && (wanted.has(b) || b === prefetch)) failed.set(key,elapsed+30);
    } finally {
      clearTimeout(timer);
      pending.delete(key);
    }
  }

  async function decodePhoto(tile, data, key) {
    const url = URL.createObjectURL(new Blob([data], {type:'image/webp'}));
    try {
      const texture = await loader.loadAsync(url);
      if (loaded.get(tile.bounds.id) === tile) tile.setPhoto(texture);
      else texture.dispose();
    } catch {
      failed.set(key,elapsed+30);
      photos.remove(key);
    } finally {
      tile.decoding = false;
      URL.revokeObjectURL(url);
    }
  }

  function pump(cloud) {
    let built = false, waiting = false;
    for (const b of wanted) {
      const parent = b.parentId ? loaded.get(b.parentId) : root;
      if (!parent) continue;
      let tile = loaded.get(b.id);
      for (const ext of ['bin','webp']) {
        if (ext === 'bin' ? tile : !cloud || tile?.texture || tile?.decoding) continue;
        const key = `${b.id}.${ext}`;
        if (pending.has(key) || failed.get(key)>elapsed) continue;
        const data = (ext === 'bin' ? elevation : photos).get(key);
        if (!data) {
          if (pending.size >= 4) return;
          const request = new AbortController();
          pending.set(key,{bounds:b,request});
          download(b,ext,request);
        } else if (ext === 'bin') {
          if (built || loaded.size >= limit || parent.amount < 1) { waiting = true; continue; }
          try {
            tile = meshTile(b,parent,data,base);
          } catch {
            failed.set(key,elapsed+30);
            elevation.remove(key);
            continue;
          }
          surface.add(tile.mesh);
          coverPatch(parent.geometry,parent.cols,tile.rect,true);
          loaded.set(b.id,tile);
          parent.children = (parent.children || 0) + 1;
          built = dirty = true;
        } else if (tile && parent.texture && parent.blend.value === 1) {
          tile.decoding = true;
          decodePhoto(tile,data,key);
        }
      }
    }
    if (waiting || !prefetch || pending.size || elapsed-lastMove < 0.6) return;
    for (const ext of cloud ? ['bin','webp'] : ['bin']) {
      const key = `${prefetch.id}.${ext}`;
      if (!(ext === 'bin' ? elevation : photos).entries.has(key) && !failed.has(key)) {
        const request = new AbortController();
        pending.set(key,{bounds:prefetch,request});
        download(prefetch,ext,request);
        break;
      }
    }
  }

  return {
    photoChanged: false,
    update(camera, focus, distance, dt, cloud, contours, interacting = false) {
      this.photoChanged = false;
      elapsed += dt;
      root.texture = base.satMat.map;
      // Freeze the mesh, not just downloads, through gestures, inertia and
      // scripted flights. Ignore vertical camera tracking caused by the DEM.
      if (interacting || stage.dataset.moving === 'true' || lastAspect !== camera.aspect ||
          Math.abs(focus.x-lastX)>1e-5 || Math.abs(focus.z-lastZ)>1e-5 ||
          Math.abs(distance-lastDistance)>1e-5 || direction.angleTo(camera.quaternion)>1e-5) {
        lastX = focus.x; lastZ = focus.z; lastAspect = camera.aspect;
        lastDistance = distance;
        direction.copy(camera.quaternion);
        lastMove = elapsed;
        rescan = true;
        if (stage.dataset.settled !== 'false') stage.dataset.settled = 'false';
      }
      const frozen = elapsed-lastMove < 0.22;
      if (!frozen && rescan) {
        choose(camera,focus,distance);
        rescan = false;
      }
      if (!frozen && wanted.size && elapsed >= nextPump) {
        pump(cloud);
        nextPump = elapsed + 0.04;
      }
      const c = (focus.x+WORLD_W/2)/stepX, r = (focus.z+WORLD_D/2)/stepZ;
      let best = 0, ready = 0;
      // Only fade a parent after its last child has restored its triangles.
      for (const tile of loaded.values()) {
        const b = tile.bounds;
        const active = wanted.has(b) || tile.children > 0;
        // A child and its siblings completely cover a parent once all nine
        // (level 2) or four (level 3) replacement rectangles have arrived.
        tile.mesh.visible = tile.children !== (b.level === 1 ? 9 : 4);
        if (!frozen && !active && tile.amount === 0) {
          unload(tile);
          continue;
        }
        const amount = frozen ? tile.amount : THREE.MathUtils.clamp(tile.amount + (active ? 1 : -1) * dt * 3,0,1);
        if (amount !== tile.amount) dirty = true;
        tile.amount = amount;
        if (tile.texture) {
          const next = frozen ? tile.blend.value : Math.min(amount,tile.blend.value+dt*3);
          if (next !== tile.blend.value) this.photoChanged = true;
          tile.blend.value = next;
        }
        tile.update(cloud,contours);
        if (wanted.has(b) && amount === 1 && (!cloud || tile.blend.value === 1)) {
          ready++;
          if (c>=b.c0 && c<b.c1 && r>=b.r0 && r<b.r1) best = Math.max(best,b.level);
        }
      }
      // Update after all fades/removals so both sides agree in this frame.
      if (dirty || this.photoChanged) {
        for (const tile of loaded.values()) if (tile.texture) photoWeights(tile,loaded);
      }
      const settled = String(!frozen && ready === wanted.size && ready === loaded.size);
      if (stage.dataset.settled !== settled) stage.dataset.settled = settled;
      const label = String(best);
      if (stage.dataset.level !== label) stage.dataset.level = label;
      const count = String(loaded.size);
      if (stage.dataset.resident !== count) stage.dataset.resident = count;
      const message = !wanted.size ? '' : `${levels[best]} · ${cloud ? '影像约 '+[430,100,30,10][best]+' 米/像素 · ' : ''}高程约 ${[2100,200,90,30][best]} 米/格`;
      if (status.textContent !== message) status.textContent = message;
      const changed = dirty;
      dirty = false;
      return changed;
    },
    heightAt(x,z,fallback) {
      const c = (x+WORLD_W/2)/stepX, r = (z+WORLD_D/2)/stepZ;
      let best;
      for (const tile of loaded.values()) {
        const b = tile.bounds;
        if (c>=b.c0 && c<b.c1 && r>=b.r0 && r<b.r1 && (!best || best.bounds.level<b.level)) best=tile;
      }
      return best ? best.sample(c,r) : fallback;
    },
    dispose() {
      disposed = true;
      for (const {request} of pending.values()) request.abort();
      for (const tile of [...loaded.values()].reverse()) unload(tile);
    },
  };
}
