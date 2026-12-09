import * as THREE from './vendor/three.module.min.mjs';
import { OrbitControls } from './vendor/OrbitControls.mjs';

const BBOX = { lonMin: 102.2, lonMax: 116.8, latMin: 30.8, latMax: 39.2 };
const COS_MID_LAT = Math.cos((35.0 * Math.PI) / 180);
const WORLD_W = 24.0;
const WORLD_D = WORLD_W * ((BBOX.latMax - BBOX.latMin) / ((BBOX.lonMax - BBOX.lonMin) * COS_MID_LAT));

const STATION_GEO = {
  1: { lon: 114.62, lat: 31.83, defX: 845, defY: 495 }, // 何家冲 (河南罗山)
  2: { lon: 113.10, lat: 33.43, defX: 755, defY: 435 }, // 独树镇 (河南方城)
  3: { lon: 110.58, lat: 33.80, defX: 620, defY: 425 }, // 庾家河 (陕西丹凤)
  4: { lon: 106.30, lat: 33.91, defX: 425, defY: 470 }, // 两当 (甘肃两当)
  5: { lon: 106.21, lat: 35.67, defX: 340, defY: 255 }, // 六盘山 (宁夏隆德，历史第6站)
  6: { lon: 105.73, lat: 35.52, defX: 230, defY: 345 }, // 静宁 (甘肃静宁，历史第5站)
  7: { lon: 107.47, lat: 35.29, defX: 490, defY: 315 }, // 四坡村 (陕甘沿线)
  8: { lon: 106.79, lat: 35.16, defX: 385, defY: 370 }, // 安口窑 (甘肃华亭)
  9: { lon: 108.77, lat: 36.82, defX: 545, defY: 200 }, // 永宁山 (陕西志丹)
  10: { lon: 110.02, lat: 37.25, defX: 660, defY: 165 }, // 永坪 (陕西延川，终点)
};

// Historically grounded corridor pass/valley waypoints by consecutive history_order leg.
const LEG_PASS_WAYPOINTS = {
  '1-2': [[114.08, 32.45], [113.52, 33.02]],
  '2-3': [[112.15, 33.62], [111.18, 33.92]],
  '3-4': [[109.65, 33.82], [108.55, 33.68], [107.35, 33.88]],
  '4-5': [[105.92, 34.48], [105.75, 34.98]],
  '5-6': [[105.98, 35.60]],
  '6-7': [[106.82, 35.48]],
  '7-8': [[107.12, 35.22]],
  '8-9': [[107.68, 35.72], [108.35, 36.28]],
  '9-10': [[109.42, 37.06]],
};

const PROVINCE_FONT = {
  '河南省': '#6B5B46',
  '陕西省': '#63533F',
  '甘肃省': '#665742',
  '宁夏回族自治区': '#63533F',
};

const LABEL_OFFSETS = {
  5: [0, -18],
  6: [-34, 4],
  7: [34, 6],
  8: [-28, 18],
  9: [-24, -6],
  10: [34, -8],
};

const RIVERS = [
  {
    width: 0.082,
    pts: [
      [103.5, 36.02], [104.25, 36.55], [105.6, 37.55], [106.7, 38.7],
      [110.75, 39.05], [110.48, 37.45], [110.25, 35.65], [110.28, 34.62],
      [111.55, 34.78], [113.5, 34.92], [115.1, 35.45], [116.5, 36.2],
    ],
  },
  {
    width: 0.055,
    pts: [
      [104.5, 35.05], [105.7, 34.58], [107.1, 34.37], [108.95, 34.42], [110.25, 34.60],
    ],
  },
  {
    width: 0.055,
    pts: [
      [106.35, 33.15], [107.8, 33.05], [109.1, 32.68], [110.8, 32.55], [112.15, 32.02], [113.8, 31.1],
    ],
  },
  {
    width: 0.05,
    pts: [
      [113.3, 32.38], [114.2, 32.22], [115.2, 32.32], [116.5, 32.55],
    ],
  },
];

const TERRAIN_DECALS = [
  { text: '秦岭', lon: 108.55, lat: 33.62, reliefColor: '#7D6D57', satColor: '#FBF5E6', width: 2.0, height: 0.74, dy: 0.11 },
  { text: '黄河', lon: 111.75, lat: 35.12, reliefColor: '#51737E', satColor: '#CDE8F2', width: 2.0, height: 0.74, dy: 0.09 },
];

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

function readStations() {
  const buttons = Array.from(document.querySelectorAll('.hl-order-btn[data-station-no]'));
  const stations = buttons.map((btn) => {
    const no = Number(btn.dataset.stationNo) || 0;
    const base = STATION_GEO[no] || { lon: 108.5, lat: 34.5, defX: 500, defY: 300 };
    const mapX = Number(btn.dataset.mapX) || base.defX;
    const mapY = Number(btn.dataset.mapY) || base.defY;
    const dLon = (mapX - base.defX) * (14.6 / 900);
    const dLat = -(mapY - base.defY) * (8.4 / 520);
    return {
      stationNo: no,
      historyOrder: Number(btn.dataset.historyOrder) || no,
      name: btn.dataset.name || String(no),
      published: btn.dataset.published === 'true',
      finale: btn.dataset.finale === 'true',
      active: btn.classList.contains('is-active'),
      lon: clamp(base.lon + dLon, 102.4, 116.6),
      lat: clamp(base.lat + dLat, 31.0, 39.0),
      canonical: Math.hypot(dLon, dLat) < 0.08,
    };
  });
  stations.sort((a, b) => a.historyOrder - b.historyOrder);
  return stations;
}

function lonLatToWorld(lon, lat) {
  const nx = (lon - BBOX.lonMin) / (BBOX.lonMax - BBOX.lonMin);
  const ny = (lat - BBOX.latMin) / (BBOX.latMax - BBOX.latMin);
  return {
    x: (nx - 0.5) * WORLD_W,
    z: (0.5 - ny) * WORLD_D,
  };
}

function worldToLonLat(x, z) {
  const nx = x / WORLD_W + 0.5;
  const ny = 0.5 - z / WORLD_D;
  return {
    lon: BBOX.lonMin + nx * (BBOX.lonMax - BBOX.lonMin),
    lat: BBOX.latMin + ny * (BBOX.latMax - BBOX.latMin),
  };
}

function elevMetersToY(elevM) {
  const norm = clamp(elevM, 0, 4600) / 4600;
  return 0.14 + 2.55 * Math.pow(norm, 0.80);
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

function makeSurfaceDecal(text, fillHex, strokeRGBA, fontPx = 42, spaced = true) {
  const cvs = document.createElement('canvas');
  cvs.width = 256;
  cvs.height = 96;
  const ctx = cvs.getContext('2d');
  ctx.clearRect(0, 0, cvs.width, cvs.height);
  ctx.font = `600 ${fontPx}px "PingFang SC", "Noto Serif SC", "Microsoft YaHei", sans-serif`;
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  ctx.lineWidth = 7;
  ctx.lineJoin = 'round';
  ctx.strokeStyle = strokeRGBA;
  const display = spaced ? text.split('').join(' ') : text;
  ctx.strokeText(display, 128, 48);
  ctx.fillStyle = fillHex;
  ctx.fillText(display, 128, 48);
  const tex = new THREE.CanvasTexture(cvs);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.anisotropy = 4;
  return tex;
}

function buildSkirtGeometry(cols, rows, heightGrid, bottomY) {
  const positions = [];
  const pushQuad = (x0, y0, z0, x1, y1, z1) => {
    positions.push(
      x0, y0, z0, x0, bottomY, z0, x1, y1, z1,
      x1, y1, z1, x0, bottomY, z0, x1, bottomY, z1
    );
  };
  const gx = (c) => (c / (cols - 1) - 0.5) * WORLD_W;
  const gz = (r) => (r / (rows - 1) - 0.5) * WORLD_D;

  for (let c = 0; c < cols - 1; c++) {
    const r = rows - 1;
    pushQuad(gx(c), heightGrid[r * cols + c], gz(r), gx(c + 1), heightGrid[r * cols + c + 1], gz(r));
  }
  for (let c = cols - 1; c > 0; c--) {
    pushQuad(gx(c), heightGrid[c], gz(0), gx(c - 1), heightGrid[c - 1], gz(0));
  }
  for (let r = 0; r < rows - 1; r++) {
    pushQuad(gx(0), heightGrid[r * cols], gz(r), gx(0), heightGrid[(r + 1) * cols], gz(r + 1));
  }
  for (let r = rows - 1; r > 0; r--) {
    const c = cols - 1;
    pushQuad(gx(c), heightGrid[r * cols + c], gz(r), gx(c), heightGrid[(r - 1) * cols + c], gz(r - 1));
  }

  const geo = new THREE.BufferGeometry();
  geo.setAttribute('position', new THREE.Float32BufferAttribute(positions, 3));
  geo.computeVertexNormals();
  return geo;
}

function buildContours(dem, heightGrid) {
  const { cols, rows, grid } = dem;
  const minorCoords = [];
  const midCoords = [];
  const majorCoords = [];

  const gridCoordToWorld = (colF, rowF, yLift) => {
    const x = (colF / (cols - 1) - 0.5) * WORLD_W;
    const z = (rowF / (rows - 1) - 0.5) * WORLD_D;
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

  return { minorCoords, midCoords, majorCoords };
}

function resampleLonLatRing(ring, maxStepDeg = 0.08) {
  const out = [];
  for (let i = 0; i < ring.length - 1; i++) {
    const [lon0, lat0] = ring[i];
    const [lon1, lat1] = ring[i + 1];
    const d = Math.hypot(lon1 - lon0, lat1 - lat0);
    const steps = Math.max(1, Math.ceil(d / maxStepDeg));
    for (let s = 0; s < steps; s++) {
      const t = s / steps;
      out.push([lon0 + (lon1 - lon0) * t, lat0 + (lat1 - lat0) * t]);
    }
  }
  if (ring.length) out.push(ring[ring.length - 1]);
  return out;
}

function buildCorridorLonLatPoints(stations) {
  const pts = [];
  for (let i = 0; i < stations.length; i++) {
    const st = stations[i];
    pts.push(new THREE.Vector3(st.lon, st.lat, 0));
    if (i < stations.length - 1) {
      const next = stations[i + 1];
      if (st.canonical && next.canonical) {
        const key = `${st.historyOrder}-${next.historyOrder}`;
        const mids = LEG_PASS_WAYPOINTS[key];
        if (mids) {
          for (const [lon, lat] of mids) {
            pts.push(new THREE.Vector3(lon, lat, 0));
          }
        }
      }
    }
  }
  return pts;
}

function showStatus(statusEl, msg, isError = false) {
  if (!statusEl) return;
  if (!msg) {
    statusEl.hidden = true;
    statusEl.textContent = '';
    statusEl.classList.remove('is-error');
    return;
  }
  statusEl.hidden = false;
  statusEl.textContent = msg;
  statusEl.classList.toggle('is-error', isError);
}

function mountThreeScene({ container, geojson, dem, stations, activeStationNo, onSelect, onContextStatus }) {
  const disposables = [];
  const trackGeo = (g) => { disposables.push(g); return g; };
  const trackMat = (m) => { disposables.push(m); return m; };
  const trackTex = (t) => { disposables.push(t); return t; };

  const width = container.clientWidth || 760;
  const height = container.clientHeight || 540;
  const isTouchDevice = () => Boolean(window.matchMedia?.('(hover: none), (pointer: coarse)')?.matches);

  const renderer = new THREE.WebGLRenderer({ antialias: true, powerPreference: 'high-performance' });
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, isTouchDevice() ? 1.5 : 2));
  renderer.setSize(width, height);
  renderer.shadowMap.enabled = true;
  renderer.shadowMap.type = THREE.PCFSoftShadowMap;
  renderer.shadowMap.autoUpdate = false;
  renderer.toneMapping = THREE.ACESFilmicToneMapping;
  renderer.toneMappingExposure = 1.04;

  const maxAniso = renderer.capabilities.getMaxAnisotropy?.() || 8;
  const shadowSize = isTouchDevice() ? 1024 : 2048;

  const scene = new THREE.Scene();
  scene.background = new THREE.Color(0xf3ece0);
  scene.fog = new THREE.Fog(0xf3ece0, 64, 125);

  const camera = new THREE.PerspectiveCamera(35, width / height, 0.5, 160);
  const DEFAULT_CAM = new THREE.Vector3(1.5, 16.0, 18.2);
  const DEFAULT_TARGET = new THREE.Vector3(0.0, 0.75, 0.25);
  camera.position.copy(DEFAULT_CAM);

  const controls = new OrbitControls(camera, renderer.domElement);
  controls.target.copy(DEFAULT_TARGET);
  controls.enableDamping = true;
  controls.dampingFactor = 0.075;
  controls.enablePan = true;
  controls.screenSpacePanning = false;
  controls.minDistance = 5.5;
  controls.maxDistance = 40;
  controls.minPolarAngle = 0.12;
  controls.maxPolarAngle = Math.PI * 0.44;
  controls.update();

  // Balanced sunlight so Sentinel-2 satellite earth & ridge shadows read naturally.
  scene.add(new THREE.HemisphereLight(0xfffdf8, 0xd4c5ad, 0.90));

  const sun = new THREE.DirectionalLight(0xfff7ea, 1.54);
  sun.position.set(17, 15, 11);
  sun.castShadow = true;
  sun.shadow.mapSize.set(shadowSize, shadowSize);
  sun.shadow.camera.near = 4;
  sun.shadow.camera.far = 55;
  sun.shadow.camera.left = -13.5;
  sun.shadow.camera.right = 13.5;
  sun.shadow.camera.top = 10;
  sun.shadow.camera.bottom = -10;
  sun.shadow.bias = -0.0005;
  scene.add(sun);

  const rim = new THREE.DirectionalLight(0xd9e4de, 0.38);
  rim.position.set(-15, 10, -14);
  scene.add(rim);

  const features = geojson.features || [];
  const corePolys = prepareCorePolygons(features);
  const { cols, rows, grid } = dem;

  const heightGrid = new Float32Array(cols * rows);
  const colorArray = new Float32Array(cols * rows * 3);
  const tmpCol = new THREE.Color();

  for (let r = 0; r < rows; r++) {
    const lat = BBOX.latMax - (BBOX.latMax - BBOX.latMin) * (r / (rows - 1));
    for (let c = 0; c < cols; c++) {
      const lon = BBOX.lonMin + (BBOX.lonMax - BBOX.lonMin) * (c / (cols - 1));
      const idx = r * cols + c;
      const elevM = grid[idx];
      const core = isInsideCore(lon, lat, corePolys);
      // Pure real SRTM height without artificial provincial cliffs.
      heightGrid[idx] = elevMetersToY(elevM);
      sampleHypsometricRGB(elevM, core, tmpCol);
      colorArray[idx * 3] = tmpCol.r;
      colorArray[idx * 3 + 1] = tmpCol.g;
      colorArray[idx * 3 + 2] = tmpCol.b;
    }
  }

  const elevMetersAt = (lon, lat) => {
    const cf = ((lon - BBOX.lonMin) / (BBOX.lonMax - BBOX.lonMin)) * (cols - 1);
    const rf = ((BBOX.latMax - lat) / (BBOX.latMax - BBOX.latMin)) * (rows - 1);
    return sampleFloatGrid(grid, cols, rows, cf, rf);
  };

  const meshYAt = (lon, lat) => {
    const cf = ((lon - BBOX.lonMin) / (BBOX.lonMax - BBOX.lonMin)) * (cols - 1);
    const rf = ((BBOX.latMax - lat) / (BBOX.latMax - BBOX.latMin)) * (rows - 1);
    return sampleFloatGrid(heightGrid, cols, rows, cf, rf);
  };

  // High-resolution continuous 3D topographic relief surface with dual materials.
  const terrainGeo = trackGeo(new THREE.PlaneGeometry(WORLD_W, WORLD_D, cols - 1, rows - 1));
  const posAttr = terrainGeo.attributes.position;
  for (let i = 0; i < heightGrid.length; i++) {
    posAttr.setZ(i, heightGrid[i]);
  }
  terrainGeo.setAttribute('color', new THREE.BufferAttribute(colorArray, 3));
  terrainGeo.computeVertexNormals();

  const satMat = trackMat(new THREE.MeshStandardMaterial({
    vertexColors: true,
    normalScale: new THREE.Vector2(0.42, 0.42),
    roughness: 0.88,
    metalness: 0.02,
    polygonOffset: true,
    polygonOffsetFactor: 1,
    polygonOffsetUnits: 1,
  }));

  const reliefMat = trackMat(new THREE.MeshStandardMaterial({
    vertexColors: true,
    normalScale: new THREE.Vector2(0.42, 0.42),
    roughness: 0.85,
    metalness: 0.02,
    polygonOffset: true,
    polygonOffsetFactor: 1,
    polygonOffsetUnits: 1,
  }));

  const terrainMesh = new THREE.Mesh(terrainGeo, reliefMat);
  terrainMesh.rotation.x = -Math.PI / 2;
  terrainMesh.castShadow = true;
  terrainMesh.receiveShadow = true;
  scene.add(terrainMesh);

  const skirtMesh = new THREE.Mesh(
    trackGeo(buildSkirtGeometry(cols, rows, heightGrid, -0.35)),
    trackMat(new THREE.MeshStandardMaterial({ color: 0xcabaa0, roughness: 0.9, metalness: 0.03 }))
  );
  skirtMesh.receiveShadow = true;
  scene.add(skirtMesh);

  const frame = new THREE.Mesh(
    trackGeo(new THREE.BoxGeometry(WORLD_W + 0.72, 0.46, WORLD_D + 0.72)),
    trackMat(new THREE.MeshStandardMaterial({ color: 0xb9a88e, roughness: 0.88, metalness: 0.04 }))
  );
  frame.position.set(0, -0.58, 0);
  frame.receiveShadow = true;
  scene.add(frame);

  const desk = new THREE.Mesh(
    trackGeo(new THREE.PlaneGeometry(92, 92)),
    trackMat(new THREE.MeshStandardMaterial({ color: 0xf3ece0, roughness: 0.96 }))
  );
  desk.rotation.x = -Math.PI / 2;
  desk.position.y = -0.82;
  desk.receiveShadow = true;
  scene.add(desk);

  // Marching-squares contour lines (minor 250m, mid 500m, major index 1000m).
  const contourGroup = new THREE.Group();
  const { minorCoords, midCoords, majorCoords } = buildContours(dem, heightGrid);
  const addContourMat = (coords, colorHex, opacity) => {
    const geo = trackGeo(new THREE.BufferGeometry());
    geo.setAttribute('position', new THREE.Float32BufferAttribute(coords, 3));
    const mat = trackMat(new THREE.LineBasicMaterial({
      color: colorHex,
      transparent: true,
      opacity,
      depthWrite: false,
    }));
    contourGroup.add(new THREE.LineSegments(geo, mat));
    return mat;
  };
  const minorContourMat = addContourMat(minorCoords, 0xfff5de, 0.22);
  const midContourMat = addContourMat(midCoords, 0xfff5de, 0.40);
  const majorContourMat = addContourMat(majorCoords, 0xfff5de, 0.70);
  scene.add(contourGroup);

  // Drape real clipped provincial borders across terrain.
  const coreBorderMat = trackMat(new THREE.LineBasicMaterial({ color: 0xf2e6cc, transparent: true, opacity: 0.85 }));
  const outerBorderMat = trackMat(new THREE.LineBasicMaterial({ color: 0xd8d0be, transparent: true, opacity: 0.38 }));
  const adaptiveDecals = [];

  for (const feat of features) {
    const props = feat.properties || {};
    const name = props.name || '';
    const isCore = Boolean(props.core);
    const geom = feat.geometry;
    if (!geom) continue;
    const polys = geom.type === 'Polygon' ? [geom.coordinates] : geom.coordinates;
    const bMat = isCore ? coreBorderMat : outerBorderMat;

    for (const poly of polys) {
      if (!poly.length || poly[0].length < 4) continue;
      const pts = resampleLonLatRing(poly[0], 0.08).map(([lon, lat]) => {
        const w = lonLatToWorld(lon, lat);
        const y = meshYAt(lon, lat) + (isCore ? 0.028 : 0.018);
        return new THREE.Vector3(w.x, y, w.z);
      });
      scene.add(new THREE.Line(trackGeo(new THREE.BufferGeometry().setFromPoints(pts)), bMat));
    }

    if (isCore && Array.isArray(props.cp)) {
      const p = lonLatToWorld(props.cp[0], props.cp[1]);
      const y = meshYAt(props.cp[0], props.cp[1]) + 0.14;
      const label = props.shortName || name;
      const texSat = trackTex(makeSurfaceDecal(label, '#FFF9EB', 'rgba(24, 28, 25, 0.86)', 42, true));
      const texRelief = trackTex(makeSurfaceDecal(label, PROVINCE_FONT[name] || '#655642', 'rgba(255, 252, 246, 0.84)', 42, true));
      const decalMat = trackMat(new THREE.MeshBasicMaterial({ map: texSat, transparent: true, depthWrite: false }));
      const decal = new THREE.Mesh(trackGeo(new THREE.PlaneGeometry(2.45, 0.92)), decalMat);
      decal.rotation.x = -Math.PI / 2;
      decal.position.set(p.x, y, p.z);
      scene.add(decal);
      adaptiveDecals.push({ mat: decalMat, texSat, texRelief });
    }
  }

  // Terrain-draped synthetic river ribbons (shown in cartographic relief mode; hidden in satellite mode).
  const riverGroup = new THREE.Group();
  const riverMat = trackMat(new THREE.MeshStandardMaterial({
    color: 0x7ea7b5,
    roughness: 0.24,
    metalness: 0.08,
  }));
  for (const river of RIVERS) {
    const basePts = river.pts.map(([lon, lat]) => new THREE.Vector3(lon, lat, 0));
    const geoSpline = new THREE.CatmullRomCurve3(basePts, false, 'catmullrom', 0.45);
    const drapedPts = geoSpline.getPoints(96).map((v) => {
      const w = lonLatToWorld(v.x, v.y);
      return new THREE.Vector3(w.x, meshYAt(v.x, v.y) + 0.02, w.z);
    });
    const curve = new THREE.CatmullRomCurve3(drapedPts);
    const mesh = new THREE.Mesh(
      trackGeo(new THREE.TubeGeometry(curve, 96, river.width, 6, false)),
      riverMat
    );
    mesh.scale.set(1, 0.24, 1);
    mesh.receiveShadow = true;
    riverGroup.add(mesh);
  }
  riverGroup.visible = false;
  scene.add(riverGroup);

  // Geographic labels (秦岭 / 黄河 / 六盘山) with light/dark halo adaptation.
  for (const item of TERRAIN_DECALS) {
    const p = lonLatToWorld(item.lon, item.lat);
    const y = meshYAt(item.lon, item.lat) + item.dy;
    const texSat = trackTex(makeSurfaceDecal(item.text, item.satColor, 'rgba(24, 28, 25, 0.86)', 34, false));
    const texRelief = trackTex(makeSurfaceDecal(item.text, item.reliefColor, 'rgba(255, 252, 246, 0.84)', 34, false));
    const mat = trackMat(new THREE.MeshBasicMaterial({ map: texSat, transparent: true, depthWrite: false }));
    const mesh = new THREE.Mesh(trackGeo(new THREE.PlaneGeometry(item.width, item.height)), mat);
    mesh.rotation.x = -Math.PI / 2;
    mesh.position.set(p.x, y, p.z);
    scene.add(mesh);
    adaptiveDecals.push({ mat, texSat, texRelief });
  }

  // Historically grounded Long March valley/pass corridor spline draped smoothly over real terrain.
  const corridorLonLat = buildCorridorLonLatPoints(stations);
  const corridorSpline = new THREE.CatmullRomCurve3(corridorLonLat, false, 'centripetal');
  const sampledLL = corridorSpline.getPoints(240);
  const liftedRoutePts = sampledLL.map((ll) => {
    const w = lonLatToWorld(ll.x, ll.y);
    return new THREE.Vector3(w.x, meshYAt(ll.x, ll.y) + 0.17, w.z);
  });
  const routeCurve = new THREE.CatmullRomCurve3(liftedRoutePts, false, 'centripetal');

  const routeMesh = new THREE.Mesh(
    trackGeo(new THREE.TubeGeometry(routeCurve, 240, 0.068, 10, false)),
    trackMat(new THREE.MeshStandardMaterial({ color: 0xc9352f, roughness: 0.38, metalness: 0.12 }))
  );
  routeMesh.castShadow = true;
  scene.add(routeMesh);

  const tracePts = sampledLL.map((ll) => {
    const w = lonLatToWorld(ll.x, ll.y);
    return new THREE.Vector3(w.x, meshYAt(ll.x, ll.y) + 0.025, w.z);
  });
  const traceMesh = new THREE.Mesh(
    trackGeo(new THREE.TubeGeometry(new THREE.CatmullRomCurve3(tracePts), 160, 0.072, 6, false)),
    trackMat(new THREE.MeshBasicMaterial({ color: 0xe68b7e, transparent: true, opacity: 0.55 }))
  );
  traceMesh.scale.set(1, 0.2, 1);
  scene.add(traceMesh);

  const pulseMesh = new THREE.Mesh(
    trackGeo(new THREE.SphereGeometry(0.145, 16, 16)),
    trackMat(new THREE.MeshBasicMaterial({ color: 0xf7ca52 }))
  );
  scene.add(pulseMesh);

  // Sculptural 3D station markers seated flush on the terrain.
  const pickTargets = [];
  const stationEntries = [];
  const pickGeo = trackGeo(new THREE.SphereGeometry(0.68, 10, 10));
  const pickMat = trackMat(new THREE.MeshBasicMaterial({ visible: false }));
  const pedestalGeo = trackGeo(new THREE.CylinderGeometry(0.105, 0.185, 0.56, 16));
  const headGeo = trackGeo(new THREE.SphereGeometry(0.215, 18, 18));
  const discGeo = trackGeo(new THREE.CylinderGeometry(0.32, 0.34, 0.06, 20));
  const finaleRingGeo = trackGeo(new THREE.TorusGeometry(0.42, 0.036, 10, 28));
  const activeRingGeo = trackGeo(new THREE.RingGeometry(0.38, 0.5, 28));

  for (const st of stations) {
    const w = lonLatToWorld(st.lon, st.lat);
    const yBase = meshYAt(st.lon, st.lat) + 0.015;
    const elevM = Math.round(elevMetersAt(st.lon, st.lat));
    const group = new THREE.Group();
    group.position.set(w.x, yBase, w.z);

    const discMat = trackMat(new THREE.MeshStandardMaterial({ color: 0xffffff, roughness: 0.6 }));
    const colMat = trackMat(new THREE.MeshStandardMaterial({ color: 0x7f2526, roughness: 0.45, metalness: 0.18 }));
    const orbMat = trackMat(new THREE.MeshStandardMaterial({ color: 0xffffff, roughness: 0.32, metalness: 0.12 }));

    const disc = new THREE.Mesh(discGeo, discMat);
    disc.position.y = 0.03;
    disc.receiveShadow = true;
    group.add(disc);

    const heightScale = st.finale ? 1.38 : 1.0;
    const col = new THREE.Mesh(pedestalGeo, colMat);
    col.scale.set(1, heightScale, 1);
    col.position.y = 0.06 + 0.28 * heightScale;
    col.castShadow = true;
    group.add(col);

    const orb = new THREE.Mesh(headGeo, orbMat);
    orb.position.y = 0.06 + 0.58 * heightScale;
    orb.castShadow = true;
    group.add(orb);

    if (st.finale) {
      const fRing = new THREE.Mesh(
        finaleRingGeo,
        trackMat(new THREE.MeshStandardMaterial({ color: 0xc49a50, roughness: 0.3, metalness: 0.5 }))
      );
      fRing.rotation.x = Math.PI / 2;
      fRing.position.y = 0.07;
      group.add(fRing);
    }

    const activeRing = new THREE.Mesh(
      activeRingGeo,
      trackMat(new THREE.MeshBasicMaterial({
        color: 0xbc3834,
        side: THREE.DoubleSide,
        transparent: true,
        opacity: 0.85,
      }))
    );
    activeRing.rotation.x = -Math.PI / 2;
    activeRing.position.y = 0.075;
    activeRing.visible = false;
    group.add(activeRing);

    const hit = new THREE.Mesh(pickGeo, pickMat);
    hit.position.y = 0.48;
    hit.userData.stationNo = st.stationNo;
    group.add(hit);
    pickTargets.push(hit);

    scene.add(group);
    stationEntries.push({
      st,
      elevM,
      group,
      discMat,
      colMat,
      orbMat,
      activeRing,
      floorPos: new THREE.Vector3(w.x, yBase, w.z),
      worldPos: new THREE.Vector3(w.x, yBase + 0.28 + 0.65 * heightScale, w.z),
    });
  }

  // DOM canvas + crisp projected HTML station labels.
  container.appendChild(renderer.domElement);
  const labelLayer = document.createElement('div');
  labelLayer.className = 'hl-3d-labels';
  container.appendChild(labelLayer);

  const labelNodes = [];
  for (const entry of stationEntries) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'hl-3d-label';
    if (entry.st.published) btn.classList.add('is-published');
    if (entry.st.finale) btn.classList.add('is-finale');
    btn.dataset.stationNo = String(entry.st.stationNo);
    btn.title = `${entry.st.name} · 海拔约 ${entry.elevM}m`;
    const numSpan = document.createElement('span');
    numSpan.className = 'hl-3d-num';
    numSpan.textContent = String(entry.st.historyOrder).padStart(2, '0');
    const nameSpan = document.createElement('span');
    nameSpan.textContent = entry.st.stationNo !== entry.st.historyOrder
      ? `${entry.st.name}(${entry.st.stationNo}组)`
      : entry.st.name;
    btn.append(numSpan, nameSpan);
    btn.addEventListener('click', () => {
      applyActive(entry.st.stationNo, true);
      onSelect?.(entry.st.stationNo);
    });
    labelLayer.appendChild(btn);
    labelNodes.push({ entry, btn, wBox: 72, hBox: 24, px: 0, py: 0, visible: false });
  }

  function measureLabelBoxes() {
    for (const item of labelNodes) {
      item.wBox = item.btn.offsetWidth || 72;
      item.hBox = item.btn.offsetHeight || 24;
    }
  }
  measureLabelBoxes();
  document.fonts?.ready?.then(() => measureLabelBoxes());

  let currentStationNo = Number(activeStationNo) || stations[0].stationNo;
  let satelliteMode = true;
  let satTexLoaded = false;
  let tween = null;

  function applySatelliteTheme(on) {
    satelliteMode = Boolean(on);
    terrainMesh.material = (satelliteMode && satTexLoaded) ? satMat : reliefMat;
    riverGroup.visible = !(satelliteMode && satTexLoaded);

    if (satelliteMode && satTexLoaded) {
      minorContourMat.color.setHex(0xfff5de);
      minorContourMat.opacity = 0.24;
      midContourMat.color.setHex(0xfff5de);
      midContourMat.opacity = 0.42;
      majorContourMat.color.setHex(0xfff5de);
      majorContourMat.opacity = 0.72;
      coreBorderMat.color.setHex(0xf2e6cc);
      coreBorderMat.opacity = 0.85;
      outerBorderMat.color.setHex(0xd8d0be);
      outerBorderMat.opacity = 0.38;
    } else {
      minorContourMat.color.setHex(0x8a7356);
      minorContourMat.opacity = 0.30;
      midContourMat.color.setHex(0x775f42);
      midContourMat.opacity = 0.46;
      majorContourMat.color.setHex(0x59442c);
      majorContourMat.opacity = 0.70;
      coreBorderMat.color.setHex(0x8e7453);
      coreBorderMat.opacity = 0.90;
      outerBorderMat.color.setHex(0xbcb09b);
      outerBorderMat.opacity = 0.60;
    }

      for (const d of adaptiveDecals) {
        d.mat.map = (satelliteMode && satTexLoaded) ? d.texSat : d.texRelief;
        d.mat.needsUpdate = true;
      }
    }

  function applyTextures(satTex, normalTex) {
    if (disposed) {
      satTex?.dispose?.();
      normalTex?.dispose?.();
      return;
    }
    if (satTex) {
      trackTex(satTex);
      satTex.colorSpace = THREE.SRGBColorSpace;
      satTex.anisotropy = maxAniso;
      satTex.minFilter = THREE.LinearMipmapLinearFilter;
      satTex.magFilter = THREE.LinearFilter;
      satTex.wrapS = THREE.ClampToEdgeWrapping;
      satTex.wrapT = THREE.ClampToEdgeWrapping;
      satMat.vertexColors = false;
      satMat.map = satTex;
      satMat.needsUpdate = true;
      satTexLoaded = true;
      applySatelliteTheme(satelliteMode);
    }
    if (normalTex) {
      trackTex(normalTex);
      normalTex.colorSpace = THREE.NoColorSpace;
      normalTex.anisotropy = maxAniso;
      normalTex.wrapS = THREE.ClampToEdgeWrapping;
      normalTex.wrapT = THREE.ClampToEdgeWrapping;
      satMat.normalMap = normalTex;
      reliefMat.normalMap = normalTex;
      satMat.needsUpdate = true;
      reliefMat.needsUpdate = true;
    }
    renderer.shadowMap.needsUpdate = true;
  }

  function tweenCamera(destPos, destTarget) {
    tween = {
      startPos: camera.position.clone(),
      startTarget: controls.target.clone(),
      destPos: destPos.clone(),
      destTarget: destTarget.clone(),
      t: 0,
    };
  }
  controls.addEventListener('start', () => { tween = null; });

  function gentleFocusStation(stationNo) {
    const entry = stationEntries.find((e) => e.st.stationNo === Number(stationNo));
    if (!entry) return;
    const nudgeTarget = DEFAULT_TARGET.clone().lerp(entry.floorPos, 0.28);
    const delta = nudgeTarget.clone().sub(controls.target);
    tweenCamera(camera.position.clone().add(delta), nudgeTarget);
  }

  function applyActive(stationNo, shouldFocus = false) {
    currentStationNo = Number(stationNo);
    for (const item of stationEntries) {
      const isActive = item.st.stationNo === currentStationNo;
      const isPub = item.st.published;
      const isFin = item.st.finale;
      item.activeRing.visible = isActive;
      item.group.scale.setScalar(isActive ? 1.24 : 1.0);

      if (isActive) {
        item.discMat.color.setHex(0xbc3834);
        item.colMat.color.setHex(0x7f2526);
        item.orbMat.color.setHex(0xdc443f);
      } else if (isFin) {
        item.discMat.color.setHex(0xf6ecd8);
        item.colMat.color.setHex(0x9a7532);
        item.orbMat.color.setHex(0xc49a50);
      } else if (isPub) {
        item.discMat.color.setHex(0xdde7d9);
        item.colMat.color.setHex(0x3a6e4c);
        item.orbMat.color.setHex(0x4e8a63);
      } else {
        item.discMat.color.setHex(0xffffff);
        item.colMat.color.setHex(0x8a5b56);
        item.orbMat.color.setHex(0xfaf6ee);
      }
    }
    for (const node of labelNodes) {
      const on = node.entry.st.stationNo === currentStationNo;
      node.btn.classList.toggle('is-active', on);
      node.btn.setAttribute('aria-pressed', on ? 'true' : 'false');
    }
    if (shouldFocus) {
      gentleFocusStation(currentStationNo);
    }
    renderer.shadowMap.needsUpdate = true;
  }
  applyActive(currentStationNo, false);

  const raycaster = new THREE.Raycaster();
  const pointerNDC = new THREE.Vector2();
  const activePointers = new Set();
  let downPt = null;

  const onPointerDown = (e) => {
    activePointers.add(e.pointerId);
    if (activePointers.size > 1) {
      downPt = null;
      return;
    }
    downPt = { id: e.pointerId, x: e.clientX, y: e.clientY };
  };
  const onPointerMove = (e) => {
    if (e.pointerType !== 'mouse' || downPt) return;
    const rect = renderer.domElement.getBoundingClientRect();
    pointerNDC.x = ((e.clientX - rect.left) / rect.width) * 2 - 1;
    pointerNDC.y = -((e.clientY - rect.top) / rect.height) * 2 + 1;
    raycaster.setFromCamera(pointerNDC, camera);
    const hits = raycaster.intersectObjects(pickTargets, false);
    renderer.domElement.classList.toggle('is-hover-pin', hits.length > 0);
  };
  const onPointerCancel = (e) => {
    activePointers.delete(e.pointerId);
    downPt = null;
  };
  const onPointerUp = (e) => {
    activePointers.delete(e.pointerId);
    if (!downPt || downPt.id !== e.pointerId || activePointers.size > 0) {
      downPt = null;
      return;
    }
    const dist = Math.hypot(e.clientX - downPt.x, e.clientY - downPt.y);
    downPt = null;
    if (dist > 6) return;
    const rect = renderer.domElement.getBoundingClientRect();
    pointerNDC.x = ((e.clientX - rect.left) / rect.width) * 2 - 1;
    pointerNDC.y = -((e.clientY - rect.top) / rect.height) * 2 + 1;
    raycaster.setFromCamera(pointerNDC, camera);
    const hits = raycaster.intersectObjects(pickTargets, false);
    if (hits.length > 0) {
      const no = Number(hits[0].object.userData.stationNo);
      if (no) {
        applyActive(no, true);
        onSelect?.(no);
      }
    }
  };

  renderer.domElement.addEventListener('pointerdown', onPointerDown);
  renderer.domElement.addEventListener('pointermove', onPointerMove);
  renderer.domElement.addEventListener('pointerup', onPointerUp);
  renderer.domElement.addEventListener('pointercancel', onPointerCancel);

  let touchOrbitOn = false;
  function applyTouchMode() {
    const coarse = isTouchDevice();
    if (!coarse || touchOrbitOn) {
      controls.enabled = true;
      controls.touches = { ONE: THREE.TOUCH.ROTATE, TWO: THREE.TOUCH.DOLLY_PAN };
      renderer.domElement.style.touchAction = 'none';
    } else {
      controls.enabled = false;
      controls.touches = { ONE: null, TWO: THREE.TOUCH.DOLLY_PAN };
      renderer.domElement.style.touchAction = 'pan-y';
    }
  }
  applyTouchMode();

  const ro = new ResizeObserver(() => {
    const w = container.clientWidth || 760;
    const h = container.clientHeight || 540;
    camera.aspect = w / h;
    camera.updateProjectionMatrix();
    renderer.setSize(w, h);
    measureLabelBoxes();
  });
  ro.observe(container);

  const tmpVec = new THREE.Vector3();
  const clock = new THREE.Clock();
  let rafId = 0;
  let disposed = false;
  let inViewport = true;
  let contextLost = false;

  function scheduleRAF() {
    if (disposed || rafId || contextLost || document.hidden || !inViewport) return;
    rafId = window.requestAnimationFrame(renderFrame);
  }
  function cancelRAF() {
    if (rafId) {
      window.cancelAnimationFrame(rafId);
      rafId = 0;
    }
  }

  const onVisibility = () => {
    if (document.hidden) cancelRAF();
    else {
      clock.getDelta();
      scheduleRAF();
    }
  };
  document.addEventListener('visibilitychange', onVisibility);

  let io = null;
  if ('IntersectionObserver' in window) {
    io = new IntersectionObserver((entries) => {
      inViewport = Boolean(entries[0]?.isIntersecting);
      if (!inViewport) cancelRAF();
      else {
        clock.getDelta();
        scheduleRAF();
      }
    }, { threshold: 0.05 });
    io.observe(container);
  }

  const onContextLost = (e) => {
    e.preventDefault();
    contextLost = true;
    cancelRAF();
    onContextStatus?.('3D 上下文暂被系统回收，可刷新页面或使用下方站点列表', true);
  };
  const onContextRestored = () => {
    contextLost = false;
    renderer.shadowMap.needsUpdate = true;
    onContextStatus?.('');
    scheduleRAF();
  };
  renderer.domElement.addEventListener('webglcontextlost', onContextLost);
  renderer.domElement.addEventListener('webglcontextrestored', onContextRestored);

  function relaxLabels(viewW, viewH) {
    const visible = labelNodes.filter((n) => n.visible);
    visible.sort((a, b) => Number(b.entry.st.stationNo === currentStationNo) - Number(a.entry.st.stationNo === currentStationNo));

    const padX = 6;
    const padY = 4;
    const topClear = viewW > 900 ? 52 : 12;
    for (let pass = 0; pass < 3; pass++) {
      for (let i = 0; i < visible.length; i++) {
        const a = visible[i];
        for (let j = i + 1; j < visible.length; j++) {
          const b = visible[j];
          const minDx = (a.wBox + b.wBox) * 0.5 + padX;
          const minDy = (a.hBox + b.hBox) * 0.5 + padY;
          const dx = b.px - a.px;
          const dy = (b.py - b.hBox * 0.5) - (a.py - a.hBox * 0.5);
          if (Math.abs(dx) < minDx && Math.abs(dy) < minDy) {
            const overlapX = minDx - Math.abs(dx);
            const overlapY = minDy - Math.abs(dy);
            const aFixed = a.entry.st.stationNo === currentStationNo;
            if (overlapY <= overlapX) {
              const dirY = dy >= 0 ? 1 : -1;
              if (aFixed) {
                b.py += dirY * overlapY;
              } else {
                a.py -= dirY * overlapY * 0.45;
                b.py += dirY * overlapY * 0.55;
              }
            } else {
              const dirX = dx >= 0 ? 1 : -1;
              if (aFixed) {
                b.px += dirX * overlapX;
              } else {
                a.px -= dirX * overlapX * 0.45;
                b.px += dirX * overlapX * 0.55;
              }
            }
          }
        }
      }
      for (const n of visible) {
        n.px = clamp(n.px, n.wBox * 0.5 + 10, viewW - n.wBox * 0.5 - 10);
        n.py = clamp(n.py, n.hBox + topClear, viewH - 12);
      }
    }
  }

  function renderFrame() {
    rafId = 0;
    if (disposed || contextLost || document.hidden || !inViewport) return;
    scheduleRAF();
    const dt = Math.min(clock.getDelta(), 0.08);
    const elapsed = clock.elapsedTime;

    if (tween) {
      tween.t = Math.min(1, tween.t + dt * 3.0);
      const ease = 1 - Math.pow(1 - tween.t, 3);
      camera.position.lerpVectors(tween.startPos, tween.destPos, ease);
      controls.target.lerpVectors(tween.startTarget, tween.destTarget, ease);
      if (tween.t >= 1) tween = null;
    }

    controls.update();

    const routeT = (elapsed * 0.11) % 1;
    routeCurve.getPointAt(routeT, pulseMesh.position);
    const activeEntry = stationEntries.find((e) => e.st.stationNo === currentStationNo);
    if (activeEntry) {
      activeEntry.activeRing.scale.setScalar(1 + 0.16 * Math.sin(elapsed * 4.2));
    }

    renderer.render(scene, camera);

    const w = renderer.domElement.clientWidth || container.clientWidth;
    const h = renderer.domElement.clientHeight || container.clientHeight;
    for (const node of labelNodes) {
      tmpVec.copy(node.entry.worldPos);
      tmpVec.project(camera);
      node.visible = tmpVec.z >= -1 && tmpVec.z <= 1;
      node.btn.hidden = !node.visible;
      if (!node.visible) continue;
      const [ox, oy] = LABEL_OFFSETS[node.entry.st.stationNo] || [0, -10];
      node.px = (tmpVec.x * 0.5 + 0.5) * w + ox;
      node.py = (-tmpVec.y * 0.5 + 0.5) * h + oy;
    }
    relaxLabels(w, h);
    for (const node of labelNodes) {
      if (!node.visible) continue;
      node.btn.style.transform = `translate3d(${node.px.toFixed(1)}px, ${node.py.toFixed(1)}px, 0) translate(-50%, -100%)`;
    }
  }
  scheduleRAF();

  return {
    applyTextures,
    selectStation(stationNo) {
      applyActive(stationNo, true);
    },
    setView(mode) {
      if (mode === 'top') {
        tweenCamera(new THREE.Vector3(0, 26.5, 1.8), DEFAULT_TARGET);
      } else {
        tweenCamera(DEFAULT_CAM, DEFAULT_TARGET);
      }
    },
    rotateBy(deg) {
      tween = null;
      const rad = (deg * Math.PI) / 180;
      const offset = camera.position.clone().sub(controls.target);
      offset.applyAxisAngle(new THREE.Vector3(0, 1, 0), rad);
      camera.position.copy(controls.target).add(offset);
      controls.update();
    },
    zoomBy(factor) {
      tween = null;
      const offset = camera.position.clone().sub(controls.target);
      const len = THREE.MathUtils.clamp(offset.length() * factor, controls.minDistance, controls.maxDistance);
      offset.setLength(len);
      camera.position.copy(controls.target).add(offset);
      controls.update();
    },
    reset() {
      tweenCamera(DEFAULT_CAM, DEFAULT_TARGET);
    },
    setTouchOrbit(on) {
      touchOrbitOn = Boolean(on);
      applyTouchMode();
    },
    setContours(visible) {
      contourGroup.visible = Boolean(visible);
      return contourGroup.visible;
    },
    toggleContours() {
      contourGroup.visible = !contourGroup.visible;
      return contourGroup.visible;
    },
    setSatellite(on) {
      applySatelliteTheme(Boolean(on));
      return satelliteMode;
    },
    toggleSatellite() {
      applySatelliteTheme(!satelliteMode);
      return satelliteMode;
    },
    destroy() {
      disposed = true;
      cancelRAF();
      ro.disconnect();
      io?.disconnect?.();
      document.removeEventListener('visibilitychange', onVisibility);
      renderer.domElement.removeEventListener('webglcontextlost', onContextLost);
      renderer.domElement.removeEventListener('webglcontextrestored', onContextRestored);
      renderer.domElement.removeEventListener('pointerdown', onPointerDown);
      renderer.domElement.removeEventListener('pointermove', onPointerMove);
      renderer.domElement.removeEventListener('pointerup', onPointerUp);
      renderer.domElement.removeEventListener('pointercancel', onPointerCancel);
      controls.dispose();
      for (const item of disposables) item?.dispose?.();
      renderer.dispose();
      renderer.domElement.remove();
      labelLayer.remove();
    },
  };
}

function syncToggleBtn(btn, on, noteEl = null) {
  if (btn) {
    btn.classList.toggle('is-active', on);
    btn.setAttribute('aria-pressed', on ? 'true' : 'false');
  }
  if (noteEl) {
    noteEl.hidden = !on;
  }
}

async function initRoute3DMap() {
  const viewport = document.getElementById('hl-map-viewport');
  const stage = document.getElementById('hl-map-stage');
  if (!viewport || !stage) return;

  const statusEl = document.getElementById('hl-map-status');
  const hintEl = document.getElementById('hl-map-hint');
  const satBtn = document.getElementById('hl-toggle-satellite');
  const contourBtn = document.getElementById('hl-toggle-contours');
  const contourNote = document.getElementById('hl-contour-note');
  const stations = readStations();
  if (!stations.length) return;

  if (hintEl && window.matchMedia?.('(hover: none), (pointer: coarse)')?.matches) {
    hintEl.textContent = '点击地标切站点 · 点“旋转视角”可 3D 旋转缩放';
  }

  const activeStationNo = stations.find((s) => s.active)?.stationNo || stations[0].stationNo;
  showStatus(statusEl, '正在加载 3D 地形沙盘…');

  let controller = null;
  let contoursOn = contourBtn?.getAttribute('aria-pressed') !== 'false';
  let satelliteOn = satBtn?.getAttribute('aria-pressed') !== 'false';

  window.HLMap3D = {
    selectStation(stationNo) { controller?.selectStation?.(stationNo); },
    setView(mode) { controller?.setView?.(mode); },
    rotateBy(deg) { controller?.rotateBy?.(deg); },
    zoomBy(factor) { controller?.zoomBy?.(factor); },
    reset() { controller?.reset?.(); },
    setTouchOrbit(on) { controller?.setTouchOrbit?.(on); },
    setContours(on) {
      contoursOn = Boolean(on);
      controller?.setContours?.(contoursOn);
      syncToggleBtn(contourBtn, contoursOn, contourNote);
    },
    toggleContours() {
      contoursOn = controller ? controller.toggleContours() : !contoursOn;
      syncToggleBtn(contourBtn, contoursOn, contourNote);
    },
    setSatellite(on) {
      satelliteOn = Boolean(on);
      controller?.setSatellite?.(satelliteOn);
      syncToggleBtn(satBtn, satelliteOn);
    },
    toggleSatellite() {
      satelliteOn = controller ? controller.toggleSatellite() : !satelliteOn;
      syncToggleBtn(satBtn, satelliteOn);
    },
  };

  document.getElementById('hl-view-3d')?.addEventListener('click', () => controller?.setView?.('3d'));
  document.getElementById('hl-view-top')?.addEventListener('click', () => controller?.setView?.('top'));
  document.getElementById('hl-rot-left')?.addEventListener('click', () => controller?.rotateBy?.(-20));
  document.getElementById('hl-rot-right')?.addEventListener('click', () => controller?.rotateBy?.(20));
  document.getElementById('hl-zoom-in')?.addEventListener('click', () => controller?.zoomBy?.(0.84));
  document.getElementById('hl-zoom-out')?.addEventListener('click', () => controller?.zoomBy?.(1.18));
  document.getElementById('hl-zoom-reset')?.addEventListener('click', () => controller?.reset?.());

  satBtn?.addEventListener('click', () => window.HLMap3D.toggleSatellite());
  contourBtn?.addEventListener('click', () => window.HLMap3D.toggleContours());

  const touchOrbitBtn = document.getElementById('hl-touch-orbit');
  touchOrbitBtn?.addEventListener('click', () => {
    const next = touchOrbitBtn.getAttribute('aria-pressed') !== 'true';
    touchOrbitBtn.setAttribute('aria-pressed', next ? 'true' : 'false');
    touchOrbitBtn.classList.toggle('is-active', next);
    touchOrbitBtn.textContent = next ? '退出旋转' : '旋转视角';
    viewport.classList.toggle('is-orbit', next);
    controller?.setTouchOrbit?.(next);
  });

  try {
    const [geoRes, demRes] = await Promise.all([
      fetch(stage.dataset.geojsonUrl),
      fetch(stage.dataset.demUrl),
    ]);
    if (!geoRes.ok) throw new Error(`GeoJSON HTTP ${geoRes.status}`);
    if (!demRes.ok) throw new Error(`DEM HTTP ${demRes.status}`);
    const [geojson, demBuf] = await Promise.all([geoRes.json(), demRes.arrayBuffer()]);
    const dem = parseDemBinary(demBuf);

    controller = mountThreeScene({
      container: stage,
      geojson,
      dem,
      stations,
      activeStationNo,
      onSelect(stationNo) {
        window.__hlOnStationSelect?.(stationNo);
      },
      onContextStatus(msg, errFlag) {
        showStatus(statusEl, msg, errFlag);
      },
    });
    controller.setContours(contoursOn);
    controller.setSatellite(satelliteOn);
    syncToggleBtn(contourBtn, contoursOn, contourNote);
    syncToggleBtn(satBtn, satelliteOn);
    showStatus(statusEl, '');

    // Stream heavy textures asynchronously after base 3D terrain renders immediately.
    const texLoader = new THREE.TextureLoader();
    Promise.all([
      texLoader.loadAsync(stage.dataset.satelliteUrl),
      texLoader.loadAsync(stage.dataset.normalUrl),
    ]).then(([satTex, normalTex]) => {
      controller?.applyTextures?.(satTex, normalTex);
    }).catch(() => {
      // Keep crisp hypsometric relief mode gracefully if WebGL/texture load fails.
      controller?.setSatellite?.(false);
      syncToggleBtn(satBtn, false);
    });
  } catch (err) {
    viewport.classList.add('is-failed');
    showStatus(statusEl, `3D 沙盘未能启动：请使用下方节点栏切换站点（${err?.message || 'WebGL 不可用'}）`, true);
  }
}

initRoute3DMap();
