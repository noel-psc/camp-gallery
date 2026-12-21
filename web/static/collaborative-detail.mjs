import * as THREE from './vendor/three.module.min.mjs';
import { BBOX, WORLD_W, WORLD_D, parseDemBinary, stationTerrain, sampleFloatGrid } from './collaborative-terrain.mjs?v=5';

export function reliefScale(value) {
  return Math.max(1, Math.min(11, Number(value))) / 11;
}

const spanX = BBOX.lonMax - BBOX.lonMin;
const spanZ = BBOX.latMax - BBOX.latMin;
const width = WORLD_W * 0.48 / spanX;
const depth = WORLD_D * 0.40 / spanZ;
const subdivisions = 10;
const smooth = THREE.MathUtils.smoothstep;

// Replace only whole cells fully inside the survey. Adjacent patches cannot
// claim the same triangle, even where two survey footprints touch.
export function patchBounds(st, cols, rows) {
  const u = (st.lon - BBOX.lonMin) / spanX;
  const v = (BBOX.latMax - st.lat) / spanZ;
  const x = (u - 0.5) * WORLD_W;
  const z = (v - 0.5) * WORLD_D;
  // The closest stations (四坡、安口) are 0.441° apart. Keep the source
  // width for UVs but leave the outer 0.02° on each side outside the mesh.
  const c0 = Math.ceil((u - 0.22 / spanX) * (cols - 1));
  const c1 = Math.floor((u + 0.22 / spanX) * (cols - 1));
  const r0 = Math.ceil((v - 0.20 / spanZ) * (rows - 1));
  const r1 = Math.floor((v + 0.20 / spanZ) * (rows - 1));
  return { x, z, c0, c1, r0, r1, st,
    box: new THREE.Box3(new THREE.Vector3(x - width / 2, 0.14, z - depth / 2),
      new THREE.Vector3(x + width / 2, 0.75, z + depth / 2)) };
}

// A WebGL plane has six consecutive indices per cell. Collapse those triangles
// only once their replacement exists; restore the original winding on eviction.
export function coverPatch(geometry, cols, bounds, covered) {
  const { c0, c1, r0, r1 } = bounds;
  const index = geometry.index;
  for (let r = r0; r < r1; r++) {
    let i = (r * (cols - 1) + c0) * 6;
    index.addUpdateRange(i, (c1 - c0) * 6);
    if (covered) {
      index.array.fill(0, i, i + (c1 - c0) * 6);
      continue;
    }
    for (let c = c0; c < c1; c++) {
      const a = r * cols + c;
      index.array[i++] = a;
      index.array[i++] = a + cols;
      index.array[i++] = a + 1;
      index.array[i++] = a + cols;
      index.array[i++] = a + cols + 1;
      index.array[i++] = a + 1;
    }
  }
  index.needsUpdate = true;
}

function edgeWeight(c, r, b) {
  return smooth(Math.min(c - b.c0, b.c1 - c, r - b.r0, b.r1 - r), 0, 3);
}

// The patch uses the overview's UVs, height datum, projection and lighting.
// Blend the full-resolution photo into the base map, not over a second surface.
function photoMaterial(base, bounds, texture, blend) {
  const material = base.clone();
  const offset = new THREE.Vector4(bounds.x / WORLD_W + 0.5, 0.5 - bounds.z / WORLD_D,
    WORLD_W / width, WORLD_D / depth);
  material.onBeforeCompile = shader => {
    base.onBeforeCompile(shader);
    shader.uniforms.localPhoto = { value: texture };
    shader.uniforms.localFrame = { value: offset };
    shader.uniforms.localFade = blend;
    shader.vertexShader = 'attribute float weight; varying float vWeight;\n' + shader.vertexShader.replace(
      '#include <begin_vertex>', '#include <begin_vertex>\nvWeight = weight;');
    shader.fragmentShader = `uniform sampler2D localPhoto; uniform vec4 localFrame;
      uniform float localFade; varying float vWeight;\n` + shader.fragmentShader.replace('#include <map_fragment>', `
      vec2 localUV = (vMapUv - localFrame.xy) * localFrame.zw + 0.5;
      vec4 overview = texture2D(map, vMapUv);
      vec4 detail = texture2D(localPhoto, localUV);
      // Match the broad tint of the two survey dates near the seam. Preserve
      // local contrast and leave the centre of the survey uncorrected.
      vec3 coarse = textureLod(map, vMapUv, 2.0).rgb;
      vec3 fine = textureLod(localPhoto, localUV, 5.5).rgb;
      float edge = smoothstep(0.14, 0.46, max(abs(localUV.x - 0.5), abs(localUV.y - 0.5)));
      detail.rgb *= mix(vec3(1.0), clamp((coarse + 0.003) / (fine + 0.003), 0.4, 2.5), edge);
      diffuseColor *= mix(overview, detail, vWeight * localFade);`);
  };
  return material;
}

export function makeDetail(buffer, bounds, base) {
  const { cols, rows, geometry, reliefMat, satMat } = base;
  const { c0, c1, r0, r1, x, z } = bounds;
  const dem = parseDemBinary(buffer);
  const terrain = stationTerrain(dem, width, depth);
  const nx = (c1 - c0) * subdivisions;
  const ny = (r1 - r0) * subdivisions;
  const geo = new THREE.PlaneGeometry(1, 1, nx, ny);
  const { position, uv } = geo.attributes;
  const target = position.clone();
  const weights = new Float32Array(position.count);
  const colors = new Float32Array(position.count * 3);
  const coarse = geometry.attributes;
  const low = new Float32Array(position.count);
  const high = new Float32Array(position.count);
  for (let i = 0; i < position.count; i++) {
    const c = c0 + (i % (nx + 1)) / subdivisions;
    const r = r0 + Math.floor(i / (nx + 1)) / subdivisions;
    const a = Math.floor(r) * cols + Math.floor(c);
    const fx = c % 1, fy = r % 1;
    // Interpolate the same two triangles as PlaneGeometry, including the diagonal.
    const p = fx + fy <= 1 ? a : a + cols + 1;
    const f = Math.abs(1 - fx - fy), g = Math.min(1 - fx, fy), h = Math.min(fx, 1 - fy);
    const u = c / (cols - 1), v = r / (rows - 1);
    const wx = (u - 0.5) * WORLD_W, wz = (v - 0.5) * WORLD_D;
    const dc = ((wx - x) / width + 0.5) * (dem.cols - 1);
    const dr = ((wz - z) / depth + 0.5) * (dem.rows - 1);
    const j = Math.round(dr) * dem.cols + Math.round(dc);
    const w = weights[i] = edgeWeight(c, r, bounds);
    low[i] = f * coarse.position.getZ(p) + g * coarse.position.getZ(a + cols) + h * coarse.position.getZ(a + 1);
    high[i] = low[i] + w * (sampleFloatGrid(terrain.heightGrid, dem.cols, dem.rows, dc, dr) - low[i]);
    position.setXYZ(i, wx, -wz, low[i]);
    target.setXYZ(i, wx, -wz, high[i]);
    uv.setXY(i, u, 1 - v);
    for (let k = 0; k < 3; k++) {
      const src = coarse.color.array;
      const color = f * src[3*p+k] + g * src[3*(a+cols)+k] + h * src[3*(a+1)+k];
      colors[i*3+k] = color + w * (terrain.colorArray[j*3+k] - color);
    }
  }
  geo.setAttribute('weight', new THREE.BufferAttribute(weights, 1));
  geo.setAttribute('color', new THREE.BufferAttribute(colors, 3));
  geo.setAttribute('position', target);
  geo.computeVertexNormals();
  geo.morphAttributes.normal = [geo.attributes.normal.clone()];
  geo.setAttribute('position', position);
  geo.computeVertexNormals();
  geo.morphAttributes.position = [target];
  const mesh = new THREE.Mesh(geo, reliefMat);
  mesh.rotation.x = -Math.PI / 2;
  mesh.receiveShadow = mesh.castShadow = true;
  const group = new THREE.Group();
  group.add(mesh);
  const lines = [];
  for (const coords of [terrain.minorCoords, terrain.midCoords, terrain.majorCoords]) {
    const points = [];
    for (let i = 0; i < coords.length; i += 6) {
      const cx = ((x + coords[i]) / WORLD_W + 0.5) * (cols - 1);
      const rz = ((z + coords[i+2]) / WORLD_D + 0.5) * (rows - 1);
      if (edgeWeight(cx, rz, bounds) < 0.9) continue;
      for (const j of [i, i + 3]) points.push(x + coords[j], coords[j+1], z + coords[j+2]);
    }
    const lineGeo = new THREE.BufferGeometry();
    lineGeo.setAttribute('position', new THREE.Float32BufferAttribute(points, 3));
    const line = new THREE.LineSegments(lineGeo, new THREE.LineBasicMaterial({ transparent: true, depthWrite: false }));
    lines.push(line);
    group.add(line);
  }
  let photo, texture;
  const blend = { value: 0 };
  return {
    group, bounds, elevation: dem.grid[Math.floor(dem.grid.length / 2)],
    setTexture(tex) {
      texture = tex;
      texture.colorSpace = THREE.SRGBColorSpace;
      texture.anisotropy = satMat.map.anisotropy;
      photo = photoMaterial(satMat, bounds, texture, blend);
    },
    heightAt(wx, wz) {
      const c = (wx / WORLD_W + 0.5) * (cols - 1) - c0;
      const r = (wz / WORLD_D + 0.5) * (rows - 1) - r0;
      if (c < 0 || c * subdivisions > nx || r < 0 || r * subdivisions > ny) return null;
      const y = sampleFloatGrid(low, nx + 1, ny + 1, c * subdivisions, r * subdivisions);
      const peak = sampleFloatGrid(high, nx + 1, ny + 1, c * subdivisions, r * subdivisions);
      return y + mesh.morphTargetInfluences[0] * (peak - y);
    },
    update(amount, photoAmount, mode, contours) {
      const cloud = mode === 'cloud';
      mesh.morphTargetInfluences[0] = amount;
      mesh.material = cloud ? photo || satMat : mode === 'bands' ? base.bandsMat : reliefMat;
      blend.value = amount * photoAmount;
      for (let i = 0; i < lines.length; i++) {
        const line = lines[i];
        line.visible = contours && amount > 0.6;
        line.material.color.setHex(cloud ? 0xfff5de : 0x775f42);
        line.material.opacity = [0.12, 0.22, 0.36][i] * smooth(amount, 0.6, 1);
      }
    },
    dispose() {
      geo.dispose();
      photo?.dispose();
      texture?.dispose();
      for (const line of lines) {
        line.geometry.dispose();
        line.material.dispose();
      }
    },
  };
}

export async function stationAsset(remote, local, signal, decode) {
  if (remote) {
    try {
      const response = await fetch(remote, {
        credentials: 'omit', signal: AbortSignal.any([signal, AbortSignal.timeout(5000)]),
      });
      if (response.ok) return await decode(response);
    } catch (error) {
      if (signal.aborted) throw error;
    }
  }
  signal.throwIfAborted();
  const response = await fetch(local, { signal });
  if (!response.ok) throw new Error('站点资源不可用');
  return decode(response);
}

// The camera drives residency, never the reverse. Keep a margin for small pans
// and fade both directions, including when the network finishes after a zoom.
export function streamTerrain(stations, base, surface, stage, status) {
  const patches = stations.map(st => patchBounds(st, base.cols, base.rows));
  let allowDetail = true;
  const active = new Map();
  const frustum = new THREE.Frustum();
  const projection = new THREE.Matrix4();
  const loader = new THREE.TextureLoader();
  const remote = (st, ext) => stage.dataset.ossTiles === '1' ? `/collaborative-tiles/${st.stationNo}.${ext}` : null;
  let dirty = false, animating = false;

  function release(bounds, slot) {
    active.delete(bounds);
    slot.request.abort();
    if (!slot.tile) return;
    coverPatch(base.geometry, base.cols, bounds, false);
    surface.remove(slot.tile.group);
    slot.tile.dispose();
    dirty = true;
  }

  async function load(bounds) {
    const slot = { request: new AbortController(), amount: 0, fade: 0 };
    active.set(bounds, slot);
    try {
      const tile = await stationAsset(remote(bounds.st, 'bin'), bounds.st.detailDem, slot.request.signal,
        async res => makeDetail(await res.arrayBuffer(), bounds, base));
      if (active.get(bounds) !== slot) { tile.dispose(); return; }
      slot.tile = tile;
      surface.add(slot.tile.group);
      coverPatch(base.geometry, base.cols, bounds, true);
      dirty = true;
    } catch {
      slot.failed = true;
    }
  }

  async function loadPhoto(bounds, slot) {
    slot.photo = 'loading';
    try {
      const texture = await stationAsset(remote(bounds.st, 'webp'), bounds.st.detailPhoto, slot.request.signal, async res => {
        const url = URL.createObjectURL(await res.blob());
        try { return await loader.loadAsync(url); } finally { URL.revokeObjectURL(url); }
      });
      if (active.get(bounds) !== slot) { texture.dispose(); return; }
      slot.tile.setTexture(texture);
      slot.photo = 'ready';
    } catch {
      slot.photo = 'failed';
    }
  }

  return {
    levels: [{name:'底图',image:430,elevation:2100},{name:'站点',image:43,elevation:210}],
    setLimit(value) {
      allowDetail = value !== 0;
      if (!allowDetail) for (const [b, slot] of active) release(b,slot);
    },
    get needsFrame() { return animating; },
    update(camera, focus, distance, dt, mode, contours) {
      const cloud = mode === 'cloud';
      if (allowDetail && distance < 5) {
        camera.updateMatrixWorld();
        projection.multiplyMatrices(camera.projectionMatrix, camera.matrixWorldInverse);
        frustum.setFromProjectionMatrix(projection);
        for (const b of patches) {
          if (!active.has(b) && frustum.intersectsBox(b.box)) load(b);
        }
      }
      animating = false;
      let best, nearest = Infinity;
      const target = 1 - smooth(distance, 1.6, 4.8);
      for (const [b, slot] of active) {
        const visible = distance < 5 && frustum.intersectsBox(b.box);
        slot.absent = visible ? 0 : (slot.absent || 0) + dt;
        const next = THREE.MathUtils.clamp(visible ? target : 0, slot.amount - dt * 3, slot.amount + dt * 3);
        if (slot.absent > 0.65) { release(b, slot); continue; }
        if (!visible || (!slot.tile && !slot.failed)) animating = true;
        if (visible) {
          const dist = b.box.distanceToPoint(focus);
          if (dist < nearest) { best = slot; nearest = dist; }
        }
        if (!slot.tile) continue;
        if (cloud && visible && !slot.photo) loadPhoto(b, slot);
        if (slot.photo === 'ready' && slot.fade < 1) {
          slot.fade = Math.min(1, slot.fade + dt * 3);
          if (cloud) dirty = true;
        }
        if (slot.photo === 'loading' || (cloud && slot.photo === 'ready' && slot.fade < 1) || next !== target) animating = true;
        if (slot.amount !== next) dirty = true;
        slot.amount = next;
        slot.tile.update(next, slot.fade, mode, contours);
      }
      const state = !best ? 'overview' : best.failed ? 'failed' : !best.tile ? 'loading' : String(best.tile.bounds.st.stationNo);
      if (stage.dataset.detail !== state) stage.dataset.detail = state;
      const imagery = !cloud || !best ? 'off' : best.failed || best.photo === 'failed' ? 'failed'
        : best.fade === 1 ? 'ready' : 'loading';
      if (stage.dataset.imagery !== imagery) stage.dataset.imagery = imagery;
      const text = !best ? `底图 · ${cloud ? '影像约 430 米/像素 · ' : ''}高程约 2100 米/格` : best.failed ? '局部高程暂不可用，保留基础地图。'
        : !best.tile ? '正在加载视野内的地形…'
        : `${best.tile.bounds.st.name}周边 · 高程约 210 米/格${cloud ? imagery === 'ready' ? ' · 影像约 43 米/像素' : ' · 使用基础影像' : ''} · 站点海拔约 ${best.tile.elevation} 米`;
      if (status.textContent !== text) status.textContent = text;
      const changed = dirty;
      dirty = false;
      return changed;
    },
    heightAt(x, z, fallback) {
      for (const slot of active.values()) {
        const y = slot.tile?.heightAt(x, z);
        if (y != null) return y;
      }
      return fallback;
    },
    dispose() { for (const [b, slot] of active) release(b, slot); },
  };
}
