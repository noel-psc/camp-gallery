import * as THREE from './vendor/three.module.min.mjs';
import { WORLD_W, WORLD_D, HEIGHT_SCALE, parseDemBinary, reliefHeights, sampleHypsometricRGB } from './hl-terrain.mjs?v=4';
import { across, down, atCell, region } from './hl-grid.mjs?v=1';
import { readElevation, storeElevation } from './hl-elevation-cache.mjs?v=1';

const routeVersion = 'route-v1';
const stepX = WORLD_W / across, stepZ = WORLD_D / down;
const cutoffs = [0, 3.2, 0.95, 0.32];
const levels = ['基础底图', '全图区块', '沿线区块', '沿线精细区块'];

export function hierarchy(ids) {
  const index = new Map();
  for (const id of ids) {
    const b = region(id);
    b.parentId = b.level > 1 ? atCell(b.level-1,b.c0,b.r0) : null;
    index.set(id,b);
  }
  return index;
}

// Intersect the vertical column above a tile with all six clip planes. For
// each plane take the most permissive X/Z corner, then intersect its allowed
// height interval. This includes off-centre ridges, even at 11x relief.
function visible(planes, b, relief) {
  let low = 0.14, high = low + relief * 9000 * HEIGHT_SCALE;
  for (const {normal:n, constant} of planes) {
    const x = (n.x > 0 ? b.c1 : b.c0)*stepX - WORLD_W/2;
    const z = (n.z > 0 ? b.r1 : b.r0)*stepZ - WORLD_D/2;
    const d = constant + n.x*x + n.z*z;
    if (n.y > 0) low = Math.max(low,-d/n.y);
    else if (n.y < 0) high = Math.min(high,-d/n.y);
    else if (d < 0) return false;
    if (low > high) return false;
  }
  return true;
}

// Descend only if EVERY visible child exists. Missing survey cells must also
// be tested, not silently skipped by iterating over keys in the manifest.
function coverage(index, camera, relief, maxLevel, limits, margin) {
  const projection = camera.projectionMatrix.clone();
  projection.elements[0] /= margin;
  projection.elements[5] /= margin;
  const { planes } = new THREE.Frustum().setFromProjectionMatrix(projection.multiply(camera.matrixWorldInverse));
  let parents = [{ c0:0, c1:across, r0:0, r1:down }];
  const choices = [];
  for (let level=1; level<=maxLevel; level++) {
    const size = region(`${level}/0/0`).c1;
    const batch = [];
    for (const p of parents) {
      for (let r=p.r0; r<p.r1; r+=size) for (let c=p.c0; c<p.c1; c+=size) {
        const id = atCell(level,c,r);
        const tile = index.get(id);
        if (!visible(planes,tile || region(id),relief)) continue;
        if (!tile || batch.length >= limits[level]) return choices;
        batch.push(tile);
      }
    }
    if (!batch.length) break;
    choices.push(batch);
    parents = batch;
  }
  return choices;
}

export function selection(index, camera, distance, mobile, previous = 0, relief = 1) {
  let maxLevel = 3;
  while (maxLevel && distance >= cutoffs[maxLevel]*(previous >= maxLevel ? 1.18 : 1)) maxLevel--;
  if (!maxLevel) return [];
  camera.updateMatrixWorld();
  // One mesh per ground tile, not a resident chain of lower resolutions.
  const limits = mobile ? [0,20,18,9] : [0,28,24,12];
  const exact = coverage(index,camera,relief,maxLevel,limits,1);
  if (!exact.length) return exact;
  // Include a pan margin only when it does not reduce the display level.
  for (const margin of [2.1,1.55,1.2]) {
    const padded = coverage(index,camera,relief,exact.length,limits,margin);
    if (padded.length === exact.length) return padded;
  }
  return exact;
}

// One survey per frame. Local imagery UVs, global normal-map UVs.
function material(source, lines, tile) {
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
    const {c0,c1,r0,r1} = tile;
    shader.uniforms.frame = {value:new THREE.Vector4(c0/across,1-r1/down,across/(c1-c0),down/(r1-r0))};
    shader.fragmentShader = 'uniform vec4 frame;\n' + shader.fragmentShader.replace('#include <map_fragment>',
      'diffuseColor *= texture2D(map, (vMapUv-frame.xy)*frame.zw);');
  };
  mat.customProgramCacheKey = () => tile ? 'route-photo-uniform' : 'route-relief-1';
  return mat;
}

export function meshTile(b, data, base) {
  const dem = parseDemBinary(data);
  if (dem.rows !== b.samples || dem.cols !== b.samples || data.byteLength !== b.samples**2*2+8) throw Error('图块尺寸不符');
  const n = b.samples-1;
  const geo = new THREE.PlaneGeometry(1,1,n,n);
  const { position, uv } = geo.attributes;
  const heights = reliefHeights(dem);
  const colors = new Float32Array(heights.length*3);
  const color = new THREE.Color();
  for (let i=0; i<heights.length; i++) {
    const col = i % b.samples, row = Math.floor(i/b.samples);
    const x = (b.c0+col/n*(b.c1-b.c0))/across, z = (b.r0+row/n*(b.r1-b.r0))/down;
    // Shared raw posts are identical; smoothing separately at a border is not.
    if (!col || !row || row === n || col === n) heights[i] = 0.14 + dem.grid[i]*HEIGHT_SCALE;
    position.setXYZ(i,(x-0.5)*WORLD_W,(0.5-z)*WORLD_D,heights[i]);
    uv.setXY(i,x,1-z);
    sampleHypsometricRGB((heights[i]-0.14)/HEIGHT_SCALE,true,color);
    color.toArray(colors,i*3);
  }
  geo.setAttribute('color',new THREE.BufferAttribute(colors,3));
  geo.computeVertexNormals();
  const lines = {value:0};
  const relief = material(base.reliefMat,lines);
  const mesh = new THREE.Mesh(geo,relief);
  mesh.rotation.x = -Math.PI/2;
  mesh.receiveShadow = true;
  let photo;
  return {
    mesh, bounds:b, geometry:geo, heights,
    get hasPhoto() { return Boolean(photo); },
    setPhoto(texture) {
      texture.colorSpace = THREE.SRGBColorSpace;
      texture.anisotropy = Math.min(4,base.satMat.map.anisotropy);
      photo = material(base.satMat,lines,b);
      photo.map = texture;
    },
    update(cloud, contours) {
      mesh.material = cloud ? photo : relief;
      lines.value = contours ? 1 : 0;
    },
    sample(c,r) {
      const i = (c-b.c0)*n/(b.c1-b.c0), j = (r-b.r0)*n/(b.r1-b.r0);
      const x = Math.min(Math.floor(i),n-1), y = Math.min(Math.floor(j),n-1);
      const f = i-x, g = j-y, a = y*b.samples+x;
      return f+g <= 1 ? heights[a]*(1-f-g)+heights[a+1]*f+heights[a+b.samples]*g
        : heights[a+b.samples+1]*(f+g-1)+heights[a+1]*(1-g)+heights[a+b.samples]*(1-f);
    },
    dispose() { geo.dispose(); relief.dispose(); photo?.map.dispose(); photo?.dispose(); },
  };
}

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

export function streamPyramid(ids, base, surface, stage, status, mobile) {
  const index = hierarchy(ids);
  const elevation = new TileCache((mobile ? 12 : 24) * 1024 * 1024);
  const photos = new TileCache((mobile ? 6 : 16) * 1024 * 1024);
  const loader = new THREE.TextureLoader();
  const failed = new Map();
  const direction = new THREE.Quaternion();
  let active = new Map(), pending, level = 0, cloud = false, contours = false;
  let elapsed = 0, lastMove = 0, rescan = true, lastX, lastZ, lastDistance, lastAspect, lastScale;
  let lastY, covered = true, lastPlan = -1;
  const inflight = new Map();
  const projection = new THREE.Matrix4(), frustum = new THREE.Frustum();
  let perimeter = [];

  // Check the perimeter against the actual viewport, not the prefetch margin.
  function coversView(camera,focus) {
    if (!level) return true;
    const c = Math.floor((focus.x+WORLD_W/2)/stepX), r = Math.floor((focus.z+WORLD_D/2)/stepZ);
    if (!active.has(atCell(level,Math.min(across-1,Math.max(0,c)),Math.min(down-1,Math.max(0,r))))) return false;
    camera.updateMatrixWorld();
    frustum.setFromProjectionMatrix(projection.multiplyMatrices(camera.projectionMatrix,camera.matrixWorldInverse));
    return !perimeter.some(b => visible(frustum.planes,b,surface.scale.y));
  }

  let retryAt = Infinity;
  stage.dataset.level = '0';
  stage.dataset.resident = '0';

  async function bytes(b, ext, signal) {
    const key = `${b.id}.${ext}`, path = `${routeVersion}/${key}`;
    const dem = ext === 'bin', cache = dem ? elevation : photos;
    const hit = cache.get(key);
    if (hit) return hit;
    function valid(data) {
      if (!(data instanceof ArrayBuffer) || data.byteLength !== b.samples**2*2+8) return false;
      const header = new DataView(data);
      return header.getUint16(0,true) === b.samples && header.getUint16(2,true) === b.samples;
    }
    if (dem) {
      const saved = await readElevation(path);
      if (valid(saved)) {
        cache.put(key,saved);
        return saved;
      }
    }
    const response = await fetch(`/hl-tiles/${path}`, {signal, credentials:'omit'});
    if (!response.ok) throw Error('地图资源未就绪');
    const data = await response.arrayBuffer();
    if (!data.byteLength || data.byteLength > 2048*1024 || (dem && !valid(data))) throw Error('图块大小异常');
    cache.put(key,data);
    if (dem) void storeElevation(path,data);
    return data;
  }

  // Keep work shared by consecutive windows. Replacing the entire request
  // queue on each pointer move would starve the leading edge on slow links.
  function retain(wanted) {
    for (const [b,request] of inflight) {
      if (!wanted.has(b)) {
        request.abort();
        inflight.delete(b);
      }
    }
    if (!pending) return;
    for (const [id,tile] of pending.tiles) {
      if (!wanted.has(tile.bounds)) {
        if (!active.has(id)) tile.dispose();
        pending.tiles.delete(id);
      }
    }
  }

  async function prepare(b) {
    const request = new AbortController();
    inflight.set(b,request);
    const timer = setTimeout(() => request.abort(),9000);
    let ext = 'bin';
    try {
      let tile = pending.tiles.get(b.id);
      if (!tile) {
        const data = await bytes(b,ext,request.signal);
        if (inflight.get(b) !== request) return;
        tile = meshTile(b,data,base);
        pending.tiles.set(b.id,tile);
      }
      if (cloud && !tile.hasPhoto) {
        ext = 'webp';
        const data = await bytes(b,ext,request.signal);
        if (inflight.get(b) !== request) return;
        const url = URL.createObjectURL(new Blob([data],{type:'image/webp'}));
        try {
          const texture = await loader.loadAsync(url);
          if (inflight.get(b) === request) tile.setPhoto(texture);
          else texture.dispose();
        } finally { URL.revokeObjectURL(url); }
      }
    } catch {
      if (inflight.get(b) === request) {
        failed.set(`${b.id}.${ext}`,elapsed+30);
        retryAt = Math.min(retryAt,elapsed+30);
        if (ext === 'webp') photos.remove(`${b.id}.${ext}`);
        lastPlan = -1;
        rescan = true;
      }
    } finally {
      clearTimeout(timer);
      if (inflight.get(b) === request) inflight.delete(b);
    }
  }

  function plan(camera, distance) {
    const options = selection(index,camera,distance,mobile,level,surface.scale.y);
    const available = b => !(failed.get(`${b.id}.bin`)>elapsed || (cloud && failed.get(`${b.id}.webp`)>elapsed));
    let batch = options.at(-1) || [];
    // If the camera outruns the buffer, don't wait for any offscreen tiles.
    if (!covered || !batch.every(available)) {
      const limits = [0,...options.map(group => group.length)];
      const exact = coverage(index,camera,surface.scale.y,options.length,limits,1);
      batch = exact.reverse().find(group => group.every(available)) || [];
    }
    if (pending && pending.batch.length === batch.length && batch.every((b,i) => pending.batch[i] === b)) return;
    retain(new Set(batch));
    const tiles = pending?.tiles || new Map();
    for (const b of batch) if (active.has(b.id)) tiles.set(b.id,active.get(b.id));
    pending = {batch,tiles};
  }

  // The last complete survey stays on screen until every new mesh and photo
  // is ready. Never remove a visible tile to give its slot to the centre.
  function commit() {
    const next = pending.tiles;
    pending = null;
    for (const [id,tile] of active) if (!next.has(id)) {
      surface.remove(tile.mesh);
      tile.dispose();
    }
    for (const [id,tile] of next) {
      if (!active.has(id)) surface.add(tile.mesh);
      tile.update(cloud,contours);
    }
    active = next;
    level = active.values().next().value?.bounds.level || 0;
    const border = new Map();
    for (const {bounds:b} of active.values()) {
      for (const c of [b.c0-1,b.c0,b.c1]) for (const r of [b.r0-1,b.r0,b.r1]) {
        if (c<0 || r<0 || c>=across || r>=down) continue;
        const id = atCell(level,c,r);
        if (!active.has(id) && !border.has(id)) border.set(id,index.get(id) || region(id));
      }
    }
    perimeter = [...border.values()];
    base.mesh.visible = !level;
    covered = true;
    if (stage.dataset.level !== String(level)) stage.dataset.level = String(level);
    stage.dataset.resident = String(active.size);
    status.textContent = !level ? '' : `${levels[level]} · ${cloud ? '影像约 '+[430,100,30,10][level]+' 米/像素 · ' : ''}高程约 ${[2100,200,90,30][level]} 米/格`;
  }

  return {
    // The renderer must not submit an incomplete scene: the canvas retains
    // the previous full frame while the input camera and downloads advance.
    get waitingForCoverage() { return !covered; },
    update(camera, focus, distance, dt, satellite, lines, interacting = false) {
      elapsed += dt;
      if (elapsed >= retryAt) {
        retryAt = Infinity;
        for (const [key,until] of failed) {
          if (until <= elapsed) failed.delete(key);
          else retryAt = Math.min(retryAt,until);
        }
        rescan = true;
      }
      if (cloud !== satellite || contours !== lines) {
        contours = lines;
        if (cloud !== satellite) {
          cloud = satellite;
          rescan = true;
          stage.dataset.settled = 'false';
        }
        const showPhotos = cloud && [...active.values()].every(t => t.hasPhoto);
        for (const t of active.values()) t.update(showPhotos,contours);
      }
      const flying = stage.dataset.moving === 'true';
      const moved = lastAspect !== camera.aspect || lastScale !== surface.scale.y ||
        Math.abs(focus.x-lastX)>1e-5 || Math.abs(focus.z-lastZ)>1e-5 ||
        Math.abs(distance-lastDistance)>1e-5 || direction.angleTo(camera.quaternion)>1e-5;
      if (moved || Math.abs(focus.y-lastY)>1e-4) {
        lastY = focus.y;
        covered = coversView(camera,focus);
        lastX = focus.x; lastZ = focus.z; lastAspect = camera.aspect;
        lastDistance = distance; lastScale = surface.scale.y;
        direction.copy(camera.quaternion);
        if (moved) lastMove = elapsed;
        rescan = true;
      }
      const moving = interacting || flying || elapsed-lastMove < 0.22;
      if (moving || rescan) {
        if (stage.dataset.settled !== 'false') stage.dataset.settled = 'false';
      }
      // Avoid surveying every intermediate zoom on a scripted flight. During
      // a pan, refill the margin even while the pointer is still held down.
      if (moving && !level) return false;
      if (flying && distance < cutoffs[1]*1.18) return false;
      if (rescan && (!covered || !moving || elapsed-lastPlan >= 0.1)) {
        plan(camera,distance);
        lastPlan = elapsed;
        rescan = false;
      }
      if (!pending) {
        if (!moving && !rescan && stage.dataset.settled !== 'true') stage.dataset.settled = 'true';
        return false;
      }
      for (const b of pending.batch) {
        if (inflight.size >= 4) break;
        const tile = pending.tiles.get(b.id);
        if (!inflight.has(b) && (!tile || (cloud && !tile.hasPhoto))) void prepare(b);
      }
      if (inflight.size || rescan) return false;
      const refill = !covered;
      commit();
      // A fast pan first commits only visible tiles, then fills the margin.
      rescan = refill && level !== 0;
      if (!moving && !rescan) stage.dataset.settled = 'true';
      return true;
    },
    heightAt(x,z,fallback) {
      if (!level) return fallback;
      const c = (x+WORLD_W/2)/stepX, r = (z+WORLD_D/2)/stepZ;
      for (const tile of active.values()) {
        const b = tile.bounds;
        if (c>=b.c0 && c<b.c1 && r>=b.r0 && r<b.r1) return tile.sample(c,r);
      }
      return fallback;
    },
    dispose() {
      retain(new Set());
      pending = null;
      for (const tile of active.values()) {
        surface.remove(tile.mesh);
        tile.dispose();
      }
      active.clear();
      base.mesh.visible = true;
    },
  };
}
