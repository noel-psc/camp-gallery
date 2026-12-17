import * as THREE from './vendor/three.module.min.mjs';
import { WORLD_W, WORLD_D, HEIGHT_SCALE, parseDemBinary, sampleHypsometricRGB } from './collaborative-terrain.mjs?v=4';
import { across, down, atCell, region } from './collaborative-grid.mjs?v=3';
import { readElevation, storeElevation } from './collaborative-elevation-cache.mjs?v=1';
import { assemble, tileAt, orbitMesh, terrainGrid } from './collaborative-lod.mjs?v=8';

const routeVersion = 'route-v1';
const stepX = WORLD_W / across, stepZ = WORLD_D / down;
const cutoffs = [0, 3.2, 0.95, 0.32];
const levels = [
  {name:'底图', image:430, elevation:2100},
  {name:'概览', image:100, elevation:200},
  {name:'沿线', image:50, elevation:90},
  {name:'精细', image:50, elevation:30},
];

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

// Partition the frustum into fine footprints, then pay for each uncovered
// footprint at the best available resolution. Never budget by centre alone:
// a wide tile can have a distant centre while its nearest corner fills the view.
export function selection(index,camera,distance,mobile,previous,relief,focus,available=()=>true,resident,limit=null) {
  let maxLevel = limit ?? 3;
  while (maxLevel && distance >= cutoffs[maxLevel]*(previous >= maxLevel ? 1.18 : 1)) maxLevel--;
  if (!maxLevel) return {batch:[], background:true};
  camera.updateMatrixWorld();
  const fc = (focus.x+WORLD_W/2)/stepX, fr = (focus.z+WORLD_D/2)/stepZ;
  // Zoom determines the finest possible survey. Separate ground-distance
  // rings keep a shallow viewing angle from extending that survey to the horizon.
  const limits = mobile ? [0,16,12,6] : [0,24,18,9];
  const rings = [0, cutoffs[1], Math.min(cutoffs[2], Math.max(mobile ? .34 : .46, distance)),
    Math.min(mobile ? .11 : .15, distance * (mobile ? .60 : .80))];
  const matrix = new THREE.Matrix4().multiplyMatrices(camera.projectionMatrix,camera.matrixWorldInverse);
  const planes = new THREE.Frustum().setFromProjectionMatrix(matrix).planes;
  const leaves = [];
  function visit(rect,level) {
    const size = level===1 ? 24 : level===2 ? 8 : 4;
    for (let r=rect.r0;r<rect.r1;r+=size) for (let c=rect.c0;c<rect.c1;c+=size) {
      const id = atCell(level,c,r);
      const b = index.get(id) ?? region(id);
      if (!visible(planes,b,relief)) continue;
      if (level < maxLevel) visit(b,level+1);
      else leaves.push(b);
    }
  }
  visit({c0:0,c1:across,r0:0,r1:down},1);
  const batch = [], used = new Set();
  // An explicit tier can refine the centre without promoting the whole view.
  // Keep the full-map overview free of tile downloads.
  if (limit > maxLevel && fc>=0 && fc<across && fr>=0 && fr<down) {
    for (let tier=limit;tier>maxLevel;tier--) {
      const centre = index.get(atCell(tier,fc,fr));
      if (centre && available(centre)) {
        batch.push(centre);
        break;
      }
    }
  }
  let uncovered = leaves;
  function rank(b) {
    if (fc>=b.c0 && fc<b.c1 && fr>=b.r0 && fr<b.r1) return -1;
    return Math.hypot(stepX*Math.max(b.c0-fc,0,fc-b.c1),stepZ*Math.max(b.r0-fr,0,fr-b.r1));
  }
  for (let level=maxLevel;level>0 && uncovered.length;level--) {
    const candidates = new Map();
    for (const leaf of uncovered) {
      const id = atCell(level,leaf.c0,leaf.r0);
      const b = index.get(id);
      if (!b || candidates.has(id) || !available(b)) continue;
      // A resident chunk gets a wider exit radius to avoid edge churn.
      const radius = rings[level] * (level > 1 && resident?.has(id) ? 1.2 : 1);
      if (rank(b) <= radius) candidates.set(id,b);
    }
    const sorted = [...candidates.values()].sort((a,b)=>rank(a)-rank(b));
    // Reserve room for coarser coverage, including on a near-horizontal view.
    const capacity = Math.min(limits[level],limits[1]-batch.length-(level>1 ? 3 : 0));
    for (const b of sorted.slice(0,Math.max(0,capacity))) {
      used.add(b.id);
      batch.push(b);
    }
    uncovered = uncovered.filter(b=>!used.has(atCell(level,b.c0,b.r0)));
  }
  batch.sort((a,b)=>rank(a)-rank(b) || b.level-a.level);
  return {batch,background:uncovered.length>0 || !batch.length};
}

// Local photo UVs, global normal-map UVs. Only fade to the base texture
// where the actual neighbour is the base, never along a fine/fine boundary.
function material(source, lines, tile) {
  const mat = source.clone();
  mat.onBeforeCompile = shader => {
    source.onBeforeCompile(shader);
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
    shader.uniforms.overview = {value:source.map};
    shader.vertexShader = 'attribute float edge; varying float edgeMix;\n'+shader.vertexShader.replace(
      '#include <begin_vertex>', '#include <begin_vertex>\nedgeMix = edge;');
    shader.fragmentShader = 'uniform vec4 frame; uniform sampler2D overview; varying float edgeMix;\n'+
      shader.fragmentShader.replace('#include <map_fragment>', `
        vec4 local = texture2D(map, (vMapUv-frame.xy)*frame.zw);
        diffuseColor *= mix(local, texture2D(overview, vMapUv), edgeMix);`);
  };
  mat.customProgramCacheKey = () => tile ? 'route-photo-uniform' : 'route-relief-1';
  return mat;
}

export function meshTile(b, data, base) {
  const dem = parseDemBinary(data);
  if (dem.rows !== b.samples || dem.cols !== b.samples || data.byteLength !== b.samples**2*2+8) throw Error('图块尺寸不符');
  const n = b.samples-1;
  const heights = new Float32Array(dem.grid.length);
  for (let i=0; i<heights.length; i++) heights[i] = .14 + dem.grid[i]*HEIGHT_SCALE;
  const geo = terrainGrid(b.samples,b.samples,heights,b);
  geo.setAttribute('edge',new THREE.BufferAttribute(new Float32Array(heights.length),1));
  const lines = {value:0};
  const relief = material(base.reliefMat,lines);
  const mesh = new THREE.Mesh(geo,relief);
  mesh.rotation.x = -Math.PI/2;
  mesh.receiveShadow = true;
  let photo;
  return {
    mesh, bounds:b, geometry:geo, heights, grid:dem.grid,
    get hasPhoto() { return Boolean(photo); },
    setPhoto(texture) {
      texture.colorSpace = THREE.SRGBColorSpace;
      texture.anisotropy = base.satMat.map.anisotropy;
      photo = material(base.satMat,lines,b);
      photo.map = texture;
    },
    update(cloud, contours) {
      // Satellite imagery doesn't use elevation colours. Build them on the
      // first model view, from the already stitched heights.
      if (!cloud && !geo.attributes.color) {
        const colors = new THREE.BufferAttribute(new Float32Array(heights.length*3),3);
        const color = new THREE.Color();
        for (let i=0;i<heights.length;i++) {
          sampleHypsometricRGB((heights[i]-.14)/HEIGHT_SCALE,true,color);
          color.toArray(colors.array,i*3);
        }
        geo.setAttribute('color',colors);
        this.orbit?.setAttribute('color',colors);
      }
      mesh.material = cloud ? photo : relief;
      lines.value = contours ? 1 : 0;
    },
    sample(c,r) {
      const i = THREE.MathUtils.clamp((c-b.c0)*n/(b.c1-b.c0),0,n);
      const j = THREE.MathUtils.clamp((r-b.r0)*n/(b.r1-b.r0),0,n);
      const x = Math.min(Math.floor(i),n-1), y = Math.min(Math.floor(j),n-1);
      const f = i-x, g = j-y, a = y*b.samples+x;
      return f+g <= 1 ? heights[a]*(1-f-g)+heights[a+1]*f+heights[a+b.samples]*g
        : heights[a+b.samples+1]*(f+g-1)+heights[a+1]*(1-g)+heights[a+b.samples]*(1-f);
    },
    dispose() { this.orbit?.dispose(); geo.dispose(); relief.dispose(); photo?.map.dispose(); photo?.dispose(); },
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
  let owners = [], dirty = false, lastCommit = 0, shownCloud = false;
  let rotating = false, movingMesh = false;
  let limit = null;
  function describe() {
    const {name,image,elevation} = levels[level];
    status.textContent = `中心：${name} · ${cloud ? '影像约 '+image+' 米/像素 · ' : ''}高程约 ${elevation} 米/格`;
  }
  function drawMode(orbit) {
    rotating = orbit;
    // The cut-out backdrop is already stitched. Reveal it before turning so
    // newly exposed ground can draw without waiting for a single network byte.
    if (orbit && base.geometry) base.mesh.visible = true;
    const fast = orbit || movingMesh;
    orbitMesh(base,fast || active.size>0);
    for (const tile of active.values()) orbitMesh(tile,fast || tile.bounds.level<level);
  }
  const matrix = new THREE.Matrix4(), frustum = new THREE.Frustum();
  let perimeter = [];

  // Check at the finest cell footprint even when the exposed edge belongs
  // to a parent. A partially covered window cannot be submitted as a frame.
  function border() {
    const edges = new Map();
    function add(c,r) {
      if (c<0 || r<0 || c>=across || r>=down || tileAt(owners,c,r)) return;
      const id = atCell(3,c,r);
      if (!edges.has(id)) edges.set(id,index.get(id) ?? region(id));
    }
    for (const {bounds:b} of active.values()) {
      for (let c=b.c0;c<b.c1;c+=4) { add(c,b.r0-1); add(c,b.r1); }
      for (let r=b.r0;r<b.r1;r+=4) { add(b.c0-1,r); add(b.c1,r); }
    }
    return [...edges.values()];
  }

  function covers(camera,focus) {
    if (!active.size) return true;
    if (!focusTile(focus)) return false;
    if (base.mesh.visible) return true;
    camera.updateMatrixWorld();
    frustum.setFromProjectionMatrix(matrix.multiplyMatrices(camera.projectionMatrix,camera.matrixWorldInverse));
    return !perimeter.some(b=>visible(frustum.planes,b,surface.scale.y));
  }
  function focusTile(focus) {
    const c = THREE.MathUtils.clamp((focus.x+WORLD_W/2)/stepX,0,across-1e-6);
    const r = THREE.MathUtils.clamp((focus.z+WORLD_D/2)/stepZ,0,down-1e-6);
    return tileAt(owners,c,r);
  }

  let retryAt = Infinity;
  stage.dataset.level = '0';
  stage.dataset.resident = '0';
  describe();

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
    const response = await fetch(`/collaborative-tiles/${path}`, {signal, credentials:'omit'});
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
      dirty = true;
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

  function plan(camera,focus,distance) {
    const available = b => !(failed.get(`${b.id}.bin`)>elapsed || (cloud && failed.get(`${b.id}.webp`)>elapsed));
    const {batch,background} = selection(index,camera,distance,mobile,level,surface.scale.y,focus,available,active,limit);
    const same = pending && pending.background===background && pending.batch.length===batch.length &&
      pending.batch.every((b,i)=>b===batch[i]);
    if (same) return;
    if (!pending && cloud===shownCloud && background===base.mesh.visible && active.size===batch.length &&
        batch.every(b=>ready(active.get(b.id))) && (focusTile(focus)?.bounds.level ?? 0)===level) {
      covered = true;
      return;
    }
    retain(new Set(batch));
    const tiles = pending?.tiles ?? new Map();
    for (const b of batch) if (active.has(b.id)) tiles.set(b.id,active.get(b.id));
    pending = {batch,tiles,background};
    dirty = true;
  }

  function ready(tile) {
    return tile && (!cloud || tile.hasPhoto);
  }

  function commit(focus,complete) {
    const {batch,tiles,background} = pending;
    const next = new Map();
    for (const b of batch) {
      const tile = tiles.get(b.id);
      if (ready(tile)) next.set(b.id,tile);
    }
    // Retain the previous surface under outstanding replacements. A late
    // photograph must never expose a hole or displace a ready foreground.
    if (!complete) {
      for (const [id,tile] of active) {
        if (ready(tile) && !next.has(id) && next.size < (mobile ? 20 : 28)) next.set(id,tile);
      }
    }
    for (const [id,tile] of active) if (!next.has(id)) {
      surface.remove(tile.mesh);
      if (!tiles.has(id)) tile.dispose();
    }
    for (const [id,tile] of next) {
      if (!active.has(id)) surface.add(tile.mesh);
      tile.update(cloud,contours);
    }
    active = next;
    // Prepare the outer seam at commit time, never in the pointer-move loop.
    owners = assemble(active,base,true);
    base.mesh.visible = background || !complete;
    perimeter = base.mesh.visible ? [] : border();
    level = focusTile(focus)?.bounds.level ?? 0;
    drawMode(rotating);
    covered = true;
    if (complete) pending = null;
    lastCommit = elapsed;
    dirty = false;
    shownCloud = cloud;
    const used = new Set([...active.values()].map(t=>t.bounds.level));
    if (base.mesh.visible) used.add(0);
    stage.dataset.level = String(level);
    stage.dataset.levels = [...used].sort().join(',');
    stage.dataset.resident = String(active.size);
    describe();
  }

  return {
    levels,
    setLimit(value) {
      limit = value;
      rescan = true;
      stage.dataset.settled = 'false';
    },
    // Keep the last frame across a jump until the new focus is available.
    get waitingForCoverage() { return !covered; },
    get needsFrame() { return stage.dataset.settled !== 'true' || failed.size > 0; },
    setMotion(value) {
      movingMesh = value;
      drawMode(rotating);
    },
    setOrbit(orbit) {
      if (rotating!==orbit) drawMode(orbit);
    },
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
          describe();
          rescan = true;
          stage.dataset.settled = 'false';
        }
        const showPhotos = cloud && [...active.values()].every(t => t.hasPhoto);
        for (const t of active.values()) t.update(showPhotos,contours);
      }
      const flying = stage.dataset.moving === 'true';
      const shifted = lastAspect !== camera.aspect || lastScale !== surface.scale.y ||
        Math.abs(focus.x-lastX)>1e-5 || Math.abs(focus.z-lastZ)>1e-5 || Math.abs(distance-lastDistance)>1e-5;
      // A stationary pivot doesn't need new geometry while turning. Retain
      // in-flight work and reconcile once with the final heading on release.
      // Translation, pinch zoom and scripted flights still stream normally.
      if (rotating && !shifted && !flying && active.size && focusTile(focus)) {
        covered = true;
        rescan = true;
        lastMove = elapsed;
        if (stage.dataset.settled !== 'false') stage.dataset.settled = 'false';
        return false;
      }
      const moved = shifted || direction.angleTo(camera.quaternion)>1e-5;
      if (moved || Math.abs(focus.y-lastY)>1e-4) {
        lastY = focus.y;
        covered = covers(camera,focus);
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
      // Skip intermediate scripted zooms, but refill the view while dragging.
      if (moving && !active.size) return false;
      if (flying && distance < cutoffs[1]*1.18) return false;
      if (rescan && (!covered || !moving || elapsed-lastPlan >= 0.1)) {
        plan(camera,focus,distance);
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
      if (!dirty || (rescan && covered)) return false;
      const complete = !inflight.size && pending.batch.every(b=>ready(pending.tiles.get(b.id)));
      if (!complete) {
        const first = pending.batch[0];
        if (!ready(pending.tiles.get(first.id))) return false;
        // An L1 pan has no intermediate survey. Do not replace the previous
        // snow cover with a patchwork of L1 and the much older base map.
        if (level===1 && first.level===1 && !pending.background) return false;
        if (covered && elapsed-lastCommit<.12) return false;
      }
      commit(focus,complete);
      if (!moving && complete) stage.dataset.settled = 'true';
      return true;
    },
    heightAt(x,z,fallback) {
      const c = (x+WORLD_W/2)/stepX, r = (z+WORLD_D/2)/stepZ;
      if (c<0 || c>=across || r<0 || r>=down) return fallback;
      return tileAt(owners,c,r)?.sample(c,r) ?? fallback;
    },
    dispose() {
      retain(new Set());
      pending = null;
      for (const tile of active.values()) {
        surface.remove(tile.mesh);
        tile.dispose();
      }
      active.clear();
      orbitMesh(base,false);
      base.orbit?.dispose();
      owners = assemble(active,base,true);
    },
  };
}
