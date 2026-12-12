import * as THREE from './vendor/three.module.min.mjs';

const BBOX = { lonMin: 102.2, lonMax: 116.8, latMin: 30.8, latMax: 39.2 };
const COS_MID_LAT = Math.cos((35.0 * Math.PI) / 180);
const WORLD_W = 24.0;
const WORLD_D = WORLD_W * ((BBOX.latMax - BBOX.latMin) / ((BBOX.lonMax - BBOX.lonMin) * COS_MID_LAT));

const HYPSOMETRIC_STOPS = [
  { elev: 0, rgb: [0xe3, 0xe8, 0xd8] },
  { elev: 280, rgb: [0xee, 0xeb, 0xdf] },
  { elev: 650, rgb: [0xf4, 0xec, 0xd8] },
  { elev: 1200, rgb: [0xec, 0xdd, 0xc0] },
  { elev: 1850, rgb: [0xdf, 0xc7, 0x9f] },
  { elev: 2600, rgb: [0xcc, 0xaf, 0x85] },
  { elev: 3500, rgb: [0xdc, 0xd1, 0xbe] },
  { elev: 4500, rgb: [0xe7, 0xdf, 0xd1] },
];

const CONTOUR_LEVELS = [
  250, 500, 750, 1000, 1250, 1500, 1750, 2000,
  2250, 2500, 2750, 3000, 3250, 3500, 3750, 4000,
];

function clamp(v, lo, hi) {
  return Math.max(lo, Math.min(hi, v));
}

// Match the map's east-west scale at the central latitude. A linear exaggeration
// keeps the same slope response in valleys and on high plateaus.
const METRES_ACROSS = (BBOX.lonMax - BBOX.lonMin) * 111320 * COS_MID_LAT;
const HEIGHT_SCALE = 11 * WORLD_W / METRES_ACROSS;

function reliefHeights({ cols, rows, grid }, scale = HEIGHT_SCALE) {
  // Separable 1:2:1 filter, replicated edges. Keep survey samples untouched for
  // elevation labels, contour crossings and hypsometric colours.
  const heights = new Float32Array(grid.length);
  for (let i = 0; i < grid.length; i++) {
    const c = i % cols;
    const left = c === 0 ? i : i - 1;
    const right = c === cols - 1 ? i : i + 1;
    heights[i] = (grid[left] + 2 * grid[i] + grid[right]) / 4;
  }
  for (let c = 0; c < cols; c++) {
    let above = heights[c];
    for (let i = c; i < rows * cols; i += cols) {
      const center = heights[i];
      const below = heights[i + cols] ?? center;
      heights[i] = 0.14 + scale * (above + 2 * center + below) / 4;
      above = center;
    }
  }
  return heights;
}

function sampleHypsometricRGB(elevM, isCore, outColor) {
  let lo = HYPSOMETRIC_STOPS[0];
  let hi = HYPSOMETRIC_STOPS[HYPSOMETRIC_STOPS.length - 1];
  for (let i = 0; i < HYPSOMETRIC_STOPS.length - 1; i++) {
    if (elevM >= HYPSOMETRIC_STOPS[i].elev && elevM <= HYPSOMETRIC_STOPS[i + 1].elev) {
      lo = HYPSOMETRIC_STOPS[i];
      hi = HYPSOMETRIC_STOPS[i + 1];
      break;
    }
  }
  const span = Math.max(1, hi.elev - lo.elev);
  const t = clamp((elevM - lo.elev) / span, 0, 1);
  let r = (lo.rgb[0] + (hi.rgb[0] - lo.rgb[0]) * t) / 255;
  let g = (lo.rgb[1] + (hi.rgb[1] - lo.rgb[1]) * t) / 255;
  let b = (lo.rgb[2] + (hi.rgb[2] - lo.rgb[2]) * t) / 255;
  if (!isCore) {
    r = r * 0.64 + 0.92 * 0.36;
    g = g * 0.64 + 0.89 * 0.36;
    b = b * 0.64 + 0.835 * 0.36;
  }
  outColor.setRGB(r, g, b, THREE.SRGBColorSpace);
}

function pointInRing(lon, lat, ring) {
  let inside = false;
  for (let i = 0, j = ring.length - 1; i < ring.length; j = i++) {
    const xi = ring[i][0];
    const yi = ring[i][1];
    const xj = ring[j][0];
    const yj = ring[j][1];
    const intersect = (yi > lat) !== (yj > lat)
      && lon < ((xj - xi) * (lat - yi)) / ((yj - yi) || 1e-12) + xi;
    if (intersect) inside = !inside;
  }
  return inside;
}

function prepareCorePolygons(features) {
  const list = [];
  for (const feat of features) {
    if (!feat.properties?.core || !feat.geometry) continue;
    const polys = feat.geometry.type === 'Polygon' ? [feat.geometry.coordinates] : feat.geometry.coordinates;
    for (const rings of polys) {
      if (!rings.length) continue;
      let minLon = Infinity;
      let maxLon = -Infinity;
      let minLat = Infinity;
      let maxLat = -Infinity;
      for (const [lon, lat] of rings[0]) {
        if (lon < minLon) minLon = lon;
        if (lon > maxLon) maxLon = lon;
        if (lat < minLat) minLat = lat;
        if (lat > maxLat) maxLat = lat;
      }
      list.push({ rings, minLon, maxLon, minLat, maxLat });
    }
  }
  return list;
}

function isInsideCore(lon, lat, corePolys) {
  for (const poly of corePolys) {
    if (lon < poly.minLon || lon > poly.maxLon || lat < poly.minLat || lat > poly.maxLat) continue;
    if (!pointInRing(lon, lat, poly.rings[0])) continue;
    let inHole = false;
    for (let h = 1; h < poly.rings.length; h++) {
      if (pointInRing(lon, lat, poly.rings[h])) {
        inHole = true;
        break;
      }
    }
    if (!inHole) return true;
  }
  return false;
}

function parseDemBinary(buf) {
  if (!buf || buf.byteLength < 8) throw new Error('DEM 数据不完整');
  const view = new DataView(buf);
  const cols = view.getUint16(0, true);
  const rows = view.getUint16(2, true);
  const minElev = view.getUint16(4, true);
  const maxElev = view.getUint16(6, true);
  if (cols < 2 || rows < 2 || buf.byteLength < 8 + cols * rows * 2) {
    throw new Error('DEM 网格尺寸异常');
  }
  const grid = new Uint16Array(buf, 8, cols * rows);
  return { cols, rows, minElev, maxElev, grid };
}

function sampleFloatGrid(arr, cols, rows, colF, rowF) {
  const cf = clamp(colF, 0, cols - 1.0001);
  const rf = clamp(rowF, 0, rows - 1.0001);
  const c0 = Math.floor(cf);
  const r0 = Math.floor(rf);
  const c1 = Math.min(cols - 1, c0 + 1);
  const r1 = Math.min(rows - 1, r0 + 1);
  const fc = cf - c0;
  const fr = rf - r0;
  return (
    arr[r0 * cols + c0] * (1 - fc) * (1 - fr)
    + arr[r0 * cols + c1] * fc * (1 - fr)
    + arr[r1 * cols + c0] * (1 - fc) * fr
    + arr[r1 * cols + c1] * fc * fr
  );
}

function buildContours(dem, heightGrid, depth = WORLD_D) {
  const { cols, rows, grid } = dem;
  const minorCoords = [];
  const midCoords = [];
  const majorCoords = [];

  const gridCoordToWorld = (colF, rowF, yLift) => {
    const x = (colF / (cols - 1) - 0.5) * WORLD_W;
    const z = (rowF / (rows - 1) - 0.5) * depth;
    const y = sampleFloatGrid(heightGrid, cols, rows, colF, rowF) + yLift;
    return [x, y, z];
  };

  const interpEdge = (edge, c, r, cN, rN, vTL, vTR, vBR, vBL, level) => {
    switch (edge) {
      case 0: {
        const t = (level - vTL) / ((vTR - vTL) || 1e-6);
        return [c + clamp(t, 0, 1) * (cN - c), r];
      }
      case 1: {
        const t = (level - vTR) / ((vBR - vTR) || 1e-6);
        return [cN, r + clamp(t, 0, 1) * (rN - r)];
      }
      case 2: {
        const t = (level - vBL) / ((vBR - vBL) || 1e-6);
        return [c + clamp(t, 0, 1) * (cN - c), rN];
      }
      default: {
        const t = (level - vTL) / ((vBL - vTL) || 1e-6);
        return [c, r + clamp(t, 0, 1) * (rN - r)];
      }
    }
  };

  const EDGE_TABLE = [
    null,
    [[3, 2]],
    [[2, 1]],
    [[3, 1]],
    [[0, 1]],
    null,
    [[0, 2]],
    [[3, 0]],
    [[3, 0]],
    [[0, 2]],
    null,
    [[0, 1]],
    [[3, 1]],
    [[2, 1]],
    [[3, 2]],
    null,
  ];

  const stride = cols >= 360 ? 2 : 1;
  for (const rawLevel of CONTOUR_LEVELS) {
    const level = rawLevel + 0.001; // avoid exact integer cell skips
    const isMajor = rawLevel % 1000 === 0;
    const isMid = !isMajor && rawLevel % 500 === 0;
    const target = isMajor ? majorCoords : isMid ? midCoords : minorCoords;
    const yLift = isMajor ? 0.022 : isMid ? 0.018 : 0.015;

    for (let r = 0; r < rows - 1; r += stride) {
      const rN = Math.min(rows - 1, r + stride);
      const rowOff = r * cols;
      const nextOff = rN * cols;
      for (let c = 0; c < cols - 1; c += stride) {
        const cN = Math.min(cols - 1, c + stride);
        const vTL = grid[rowOff + c];
        const vTR = grid[rowOff + cN];
        const vBL = grid[nextOff + c];
        const vBR = grid[nextOff + cN];
        const minV = Math.min(vTL, vTR, vBL, vBR);
        const maxV = Math.max(vTL, vTR, vBL, vBR);
        if (level < minV || level >= maxV) continue;

        const code = (vTL >= level ? 8 : 0) | (vTR >= level ? 4 : 0) | (vBR >= level ? 2 : 0) | (vBL >= level ? 1 : 0);
        if (code === 0 || code === 15) continue;

        let pairs;
        if (code === 5) {
          const avg = (vTL + vTR + vBL + vBR) * 0.25;
          pairs = avg >= level ? [[3, 0], [2, 1]] : [[3, 2], [0, 1]];
        } else if (code === 10) {
          const avg = (vTL + vTR + vBL + vBR) * 0.25;
          pairs = avg >= level ? [[0, 1], [3, 2]] : [[3, 0], [2, 1]];
        } else {
          pairs = EDGE_TABLE[code];
        }
        if (!pairs) continue;

        for (const [e0, e1] of pairs) {
          const [c0, r0] = interpEdge(e0, c, r, cN, rN, vTL, vTR, vBR, vBL, level);
          const [c1, r1] = interpEdge(e1, c, r, cN, rN, vTL, vTR, vBR, vBL, level);
          const p0 = gridCoordToWorld(c0, r0, yLift);
          const p1 = gridCoordToWorld(c1, r1, yLift);
          target.push(p0[0], p0[1], p0[2], p1[0], p1[1], p1[2]);
        }
      }
    }
  }

  return {
    minorCoords: new Float32Array(minorCoords),
    midCoords: new Float32Array(midCoords),
    majorCoords: new Float32Array(majorCoords),
  };
}

export function stationTerrain(dem, latitude) {
  const metres = 0.48 * 111320 * Math.cos(latitude * Math.PI / 180);
  const depth = WORLD_W * 0.4 * 111320 / metres;
  const heightGrid = reliefHeights(dem, 11 * WORLD_W / metres);
  const colorArray = new Float32Array(dem.grid.length * 3);
  const color = new THREE.Color();
  for (let i = 0; i < dem.grid.length; i++) {
    sampleHypsometricRGB(dem.grid[i], true, color);
    color.toArray(colorArray, i * 3);
  }
  const center = heightGrid[Math.floor(dem.grid.length / 2)];
  for (let i = 0; i < heightGrid.length; i++) heightGrid[i] -= center;
  return { depth, heightGrid, colorArray, ...buildContours(dem, heightGrid, depth) };
}

export function computeTerrain(dem, features) {
  const corePolys = prepareCorePolygons(features);
  const { cols, rows, grid } = dem;

  const heightGrid = reliefHeights(dem);
  const colorArray = new Float32Array(cols * rows * 3);
  const tmpCol = new THREE.Color();

  for (let r = 0; r < rows; r++) {
    const lat = BBOX.latMax - (BBOX.latMax - BBOX.latMin) * (r / (rows - 1));
    for (let c = 0; c < cols; c++) {
      const lon = BBOX.lonMin + (BBOX.lonMax - BBOX.lonMin) * (c / (cols - 1));
      const idx = r * cols + c;
      const elevM = grid[idx];
      const core = isInsideCore(lon, lat, corePolys);
      sampleHypsometricRGB(elevM, core, tmpCol);
      colorArray[idx * 3] = tmpCol.r;
      colorArray[idx * 3 + 1] = tmpCol.g;
      colorArray[idx * 3 + 2] = tmpCol.b;
    }
  }
  return { heightGrid, colorArray, ...buildContours(dem, heightGrid) };
}

export { BBOX, WORLD_W, WORLD_D, clamp, parseDemBinary, sampleFloatGrid };

// HLT2: linear, smoothed relief. Reject caches from the old height model.
const MAGIC = 0x32544c48;
const HEADER = 8;
function checksum(words, start = 0) {
  let h = 2166136261;
  for (let i = start; i < words.length; i++) h = Math.imul(h ^ words[i], 16777619);
  return h >>> 0;
}

function sourceHash(dem, features) {
  return (checksum(dem.grid) ^ checksum(new TextEncoder().encode(JSON.stringify(features)))) >>> 0;
}

export function encodeTerrain(dem, features) {
  const { heightGrid, colorArray, minorCoords, midCoords, majorCoords } = computeTerrain(dem, features);
  const arrays = [heightGrid, colorArray, minorCoords, midCoords, majorCoords];
  const data = new Float32Array(arrays.reduce((n, a) => n + a.length, HEADER));
  const words = new Uint32Array(data.buffer);
  words.set([MAGIC, 0, dem.cols, dem.rows, sourceHash(dem, features),
    minorCoords.length, midCoords.length, majorCoords.length]);
  let offset = HEADER;
  for (const a of arrays) {
    data.set(a, offset);
    offset += a.length;
  }
  words[1] = checksum(words, 2);
  return data.buffer;
}

export function decodeTerrain(buffer, dem, features) {
  const words = new Uint32Array(buffer);
  const [magic, hash, cols, rows, source, minor, mid, major] = words;
  const n = cols * rows;
  if (magic !== MAGIC || cols !== dem.cols || rows !== dem.rows ||
      minor % 6 || mid % 6 || major % 6 || words.length !== HEADER + n * 4 + minor + mid + major ||
      source !== sourceHash(dem, features) || hash !== checksum(words, 2)) {
    throw new Error('预计算地形与地图数据不匹配');
  }
  const data = new Float32Array(buffer);
  let offset = HEADER;
  function take(length) {
    const start = offset;
    offset += length;
    return data.subarray(start, offset);
  }
  return {
    heightGrid: take(n), colorArray: take(n * 3),
    minorCoords: take(minor), midCoords: take(mid), majorCoords: take(major),
  };
}

export function resolveTerrain(buffer, dem, features) {
  if (buffer) {
    try {
      return decodeTerrain(buffer, dem, features);
    } catch (error) {
      console.warn(error);
    }
  }
  return computeTerrain(dem, features);
}
