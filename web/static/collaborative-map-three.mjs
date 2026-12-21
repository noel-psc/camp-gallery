import * as THREE from './vendor/three.module.min.mjs';
import terrainLegs from './collaborative-path.mjs?v=1';
import { OrbitControls } from './vendor/OrbitControls.mjs';
import { streamTerrain, reliefScale } from './collaborative-detail.mjs?v=12';
import { clipTerrainRows, terrainGrid } from './collaborative-lod.mjs?v=11';
import { streamPyramid } from './collaborative-pyramid.mjs?v=17';
import { BBOX, WORLD_W, WORLD_D, HEIGHT_SCALE, clamp, parseDemBinary, resolveTerrain, sampleFloatGrid } from './collaborative-terrain.mjs?v=5';

// Lower limits in metres. Keep the same key from the whole route to a single hillside.
const ELEVATION_BANDS = [
  [0, '#549c79'], [200, '#8dc375'], [500, '#c6d990'], [1000, '#f5e5a1'],
  [1500, '#edc278'], [2000, '#dc985b'], [2500, '#bb7645'], [3000, '#875538'],
];

function elevationMaterial(contours) {
  const mat = new THREE.MeshBasicMaterial({
    toneMapped: false, polygonOffset: true, polygonOffsetFactor: 1, polygonOffsetUnits: 1,
  });
  mat.onBeforeCompile = shader => {
    shader.uniforms.bandContours = contours;
    shader.uniforms.bandColors = { value: ELEVATION_BANDS.map(([, color]) => new THREE.Color(color)) };
    // Read the stitched, morphed height before the visual exaggeration of the scene.
    shader.vertexShader = 'varying float metres; varying float shade;\n' + shader.vertexShader.replace(
      '#include <morphtarget_vertex>', `#include <morphtarget_vertex>
      metres = (transformed.z - 0.14) / ${HEIGHT_SCALE};
      shade = 1.0 + 0.22 * dot(normal.xy, vec2(-0.707, 0.707));`);
    shader.fragmentShader = `varying float metres; varying float shade;
      uniform bool bandContours; uniform vec3 bandColors[${ELEVATION_BANDS.length}];\n` +
      shader.fragmentShader.replace('#include <color_fragment>', `
        float edge = clamp(0.5 * fwidth(metres), 0.01, 35.0);
        vec3 band = bandColors[0];
        ${ELEVATION_BANDS.slice(1).map(([min], i) =>
          `band = mix(band, bandColors[${i+1}], smoothstep(-edge, edge, metres - ${min}.0));`).join('\n')}
        diffuseColor.rgb = band * shade;
        if (bandContours) {
          float distanceToLine = abs(mod(metres + 125.0, 250.0) - 125.0);
          diffuseColor.rgb *= mix(0.48, 1.0, smoothstep(0.0, edge * 2.5, distanceToLine));
        }
      `);
  };
  return mat;
}

// WGS84 locality references, not historic building or crossing coordinates.
// See docs/COLLABORATIVE_ROUTE.md. Keys are activity IDs, not chronology.
const STATION_GEO = {
  1: { lon: 114.30252, lat: 31.81749, defX: 845, defY: 495 }, // 何冲村
  2: { lon: 113.15969, lat: 33.32543, defX: 755, defY: 435 }, // 独树镇，不是七里岗
  3: { lon: 110.41556, lat: 33.86972, defX: 620, defY: 425 }, // 庾家河
  4: { lon: 106.30158, lat: 33.91025, defX: 425, defY: 470 }, // 两当城关
  5: { lon: 106.20528, lat: 35.65944, defX: 340, defY: 255 }, // 六盘山山系
  6: { lon: 105.72301, lat: 35.52036, defX: 230, defY: 345 }, // 静宁城关
  7: { lon: 107.234, lat: 35.331, defX: 490, defY: 315 }, // 泾川四坡
  8: { lon: 106.79278, lat: 35.22194, defX: 385, defY: 370 }, // 华亭安口
  9: { lon: 108.75434, lat: 36.56013, defX: 545, defY: 200 }, // 永宁山古寨
  10: { lon: 109.82429, lat: 37.01027, defX: 660, defY: 165 }, // 永坪镇
};

// Illustrative course legs keyed by directed station numbers, not display order.
const LEG_PASS_WAYPOINTS = {
  // 信阳城南东双河与柳林之间、桐柏山区、平氏、泌阳城东
  '1-2': [[114.082, 31.97], [113.33296, 32.33725], [113.07806, 32.52861], [113.36, 32.73]],
  // 拐河、叫河、卢氏文峪一带
  '2-3': [[113.00583, 33.45972], [111.30333, 33.85222], [111.11611, 34.045]],
  // 转战半年多后经子午、沣峪口再出发；周至、佛坪老城、留坝江口、双石铺
  '3-4': [[108.89362, 34.05805], [108.81889, 34.01889], [108.20639, 34.15278],
    [107.74722, 33.79862], [107.05002, 33.73052], [106.52466, 33.91705]],
  // 天水、新阳一带渡渭河、秦安
  '4-6': [[105.74238, 34.57952], [105.51306, 34.68583], [105.66861, 34.85861]],
  '6-5': [[105.80989, 35.70379], [106.11667, 35.6125]], // 兴隆、隆德
  '5-7': [[106.296, 35.6932], [106.68611, 35.53917], [107.19639, 35.36889]], // 瓦亭、平凉、王村
  '7-8': [[107.28472, 35.12222], [107.17667, 35.16778]], // 上良、梁原回旋区
  '8-9': [[106.85694, 35.475], [107.35, 35.5875], [107.63528, 35.73556], [107.95722, 35.89139]], // 四十里铺、新城、西峰、板桥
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

export function readStations(buttons) {
  const stations = Array.from(buttons, (btn) => {
    const no = Number(btn.dataset.stationNo) || 0;
    const base = STATION_GEO[no] || { lon: 108.5, lat: 34.5, defX: 500, defY: 300 };
    const mapX = Number(btn.dataset.mapX) || base.defX;
    const mapY = Number(btn.dataset.mapY) || base.defY;
    return {
      stationNo: no,
      detailDem: btn.dataset.detailDem,
      detailPhoto: btn.dataset.detailPhoto,
      historyOrder: Number(btn.dataset.historyOrder) || no,
      groupNo: Number(btn.dataset.groupNo) || 0,
      name: btn.dataset.name || String(no),
      published: btn.dataset.published === 'true',
      finale: btn.dataset.finale === 'true',
      active: btn.classList.contains('is-active'),
      lon: base.lon,
      lat: base.lat,
      labelDX: mapX - base.defX,
      labelDY: mapY - base.defY,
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

export function buildCorridorLonLatPoints(stations) {
  const pts = [];
  for (const [i, st] of stations.entries()) {
    pts.push(new THREE.Vector3(st.lon, st.lat, 0));
    const next = stations[i + 1];
    if (!next) break;
    const mids = LEG_PASS_WAYPOINTS[`${st.stationNo}-${next.stationNo}`];
    if (mids) {
      for (const [lon, lat] of mids) pts.push(new THREE.Vector3(lon, lat, 0));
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

function mountThreeScene({ container, geojson, dem, terrain, stations, activeStationNo, onSelect, onContextStatus, routeIndex }) {
  const disposables = [];
  const trackGeo = (g) => { disposables.push(g); return g; };
  const trackMat = (m) => { disposables.push(m); return m; };
  const trackTex = (t) => { disposables.push(t); return t; };

  const width = container.clientWidth || 760;
  const height = container.clientHeight || 540;
  const isTouchDevice = () => Boolean(window.matchMedia?.('(hover: none), (pointer: coarse)')?.matches);
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)');

  const renderer = new THREE.WebGLRenderer({ antialias: true, powerPreference: 'high-performance' });
  // Keep the drawing buffer stable. Resizing it to accelerate one frame
  // also changes the sharpness of every already-loaded tile.
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, isTouchDevice() ? 1.5 : 2));
  renderer.setSize(width, height);
  renderer.shadowMap.enabled = true;
  renderer.shadowMap.type = THREE.PCFSoftShadowMap;
  renderer.shadowMap.autoUpdate = false;
  renderer.toneMapping = THREE.ACESFilmicToneMapping;
  renderer.toneMappingExposure = 1.04;

  const maxAniso = Math.min(routeIndex ? 8 : Infinity, renderer.capabilities.getMaxAnisotropy?.() || 8);
  const shadowSize = isTouchDevice() ? 1024 : 2048;

  const scene = new THREE.Scene();
  scene.background = new THREE.Color(0xf3ece0);
  scene.fog = new THREE.Fog(0xf3ece0, 64, 125);

  const camera = new THREE.PerspectiveCamera(35, width / height, 0.025, 160);
  // Frame the course, not the bounding rectangle of the satellite survey.
  const DEFAULT_TARGET = new THREE.Vector3(1.85, 0.40, 1.60);
  const defaultPosition = () => new THREE.Vector3(1.5, 15.6, 17.95)
    .setLength(Math.max(24, 26.5 / camera.aspect + 3.5)).add(DEFAULT_TARGET);
  camera.position.copy(defaultPosition());

  const controls = new OrbitControls(camera, renderer.domElement);
  controls.target.copy(DEFAULT_TARGET);
  controls.mouseButtons = { LEFT: THREE.MOUSE.PAN, MIDDLE: THREE.MOUSE.DOLLY, RIGHT: THREE.MOUSE.ROTATE };
  controls.zoomToCursor = true;
  controls.screenSpacePanning = false;
  controls.minDistance = routeIndex ? 0.11 : 0.44;
  controls.maxDistance = Math.max(40, camera.position.distanceTo(DEFAULT_TARGET));
  controls.minPolarAngle = 0.12;
  controls.maxPolarAngle = Math.PI * 0.38;
  controls.update();

  // Physical lighting for the relief model and frame. Photos already include sunlight.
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
  const { cols, rows, grid } = dem;
  const { heightGrid, colorArray, minorCoords, midCoords, majorCoords } = terrain;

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

  // All three layers share the same terrain geometry.
  const terrainGeo = trackGeo(terrainGrid(cols, rows, heightGrid));
  terrainGeo.setAttribute('color', new THREE.BufferAttribute(colorArray, 3));

  const satMat = trackMat(new THREE.MeshStandardMaterial({
    toneMapped: false,
    vertexColors: true,
    normalScale: new THREE.Vector2(0.16, 0.16),
    roughness: 0.88,
    metalness: 0.02,
    polygonOffset: true,
    polygonOffsetFactor: 1,
    polygonOffsetUnits: 1,
  }));

  // Work in linear light after blending surveys. Keep the photograph as fill,
  // with diffuse-only relief so turning the camera cannot move a specular glare.
  satMat.onBeforeCompile = shader => {
    shader.fragmentShader = shader.fragmentShader.replace('#include <opaque_fragment>', `
      vec3 photo = diffuseColor.rgb;
      vec3 lit = reflectedLight.directDiffuse + reflectedLight.indirectDiffuse;
      float luminance = dot(photo, vec3(0.2126, 0.7152, 0.0722));
      float highlights = smoothstep(0.18, 0.85, luminance);
      vec3 terrain = mix(0.38 * photo + 0.99 * lit, photo, 0.72 * highlights);
      float gain = 0.60 + 2.78 / (1.0 + 15.0 * luminance);
      // Reveal sun-facing slopes in dark forest without lowering the shade
      // floor. World-space lighting stays put when the camera orbits.
      vec3 slope = inverseTransformDirection(normal, viewMatrix);
      float facing = max(0.0, dot(slope.xz, normalize(vec2(17.0, 11.0))));
      float fill = facing * (1.0 - smoothstep(0.035, 0.18, luminance));
      outgoingLight = terrain * gain * (1.0 + 0.95 * fill);
      #include <opaque_fragment>
    `);
  };

  const reliefMat = trackMat(new THREE.MeshStandardMaterial({
    vertexColors: true,
    normalScale: new THREE.Vector2(0.16, 0.16),
    roughness: 0.85,
    metalness: 0.02,
    polygonOffset: true,
    polygonOffsetFactor: 1,
    polygonOffsetUnits: 1,
  }));

  const contours = { value: false };
  const bandsMat = trackMat(elevationMaterial(contours));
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
  const addContourMat = (coords) => {
    const geo = trackGeo(new THREE.BufferGeometry());
    geo.setAttribute('position', new THREE.BufferAttribute(coords, 3));
    const mat = trackMat(new THREE.LineBasicMaterial({
      transparent: true,
      depthWrite: false,
    }));
    contourGroup.add(new THREE.LineSegments(geo, mat));
    return mat;
  };
  const minorContourMat = addContourMat(minorCoords);
  const midContourMat = addContourMat(midCoords);
  const majorContourMat = addContourMat(majorCoords);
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

  // The course can be reordered. Only use a surveyed leg between matching stops.
  const path = [], stops = [];
  function addPoint(lon, lat) {
    const { x, z } = lonLatToWorld(lon, lat);
    path.push(new THREE.Vector3(x, meshYAt(lon, lat), z));
  }
  for (const [i, st] of stations.entries()) {
    stops.push(path.length);
    addPoint(st.lon, st.lat);
    const next = stations[i+1];
    if (!next) break;
    const leg = terrainLegs[`${st.stationNo}-${next.stationNo}`];
    if (leg) {
      for (let j=1; j<leg.length-1; j++) addPoint(...leg[j]);
    } else {
      const count = Math.ceil(Math.hypot(next.lon-st.lon,next.lat-st.lat)*1000);
      for (let j=1; j<count; j++) addPoint(THREE.MathUtils.lerp(st.lon,next.lon,j/count),
        THREE.MathUtils.lerp(st.lat,next.lat,j/count));
    }
  }
  const routeSegments = path.length - 1;
  const ribbon = trackGeo(new THREE.PlaneGeometry(1, 1, 1, routeSegments));
  const viewport = new THREE.Vector2(width, height);
  const tangents = new THREE.BufferAttribute(new Float32Array(ribbon.attributes.position.count * 3), 3);
  ribbon.setAttribute('courseTangent', tangents);
  const routeMesh = new THREE.Mesh(ribbon, trackMat(new THREE.MeshBasicMaterial({
    color: 0xd4372c, toneMapped: false, side: THREE.DoubleSide,
    polygonOffset: true, polygonOffsetFactor: -2, polygonOffsetUnits: -2,
    depthTest: !routeIndex, depthWrite: !routeIndex,
  })));
  routeMesh.material.onBeforeCompile = shader => {
    shader.uniforms.viewportSize = { value: viewport };
    shader.vertexShader = 'attribute vec3 courseTangent; uniform vec2 viewportSize;\n' +
      shader.vertexShader.replace('#include <project_vertex>', `
        #include <project_vertex>
        vec4 delta = projectionMatrix * modelViewMatrix * vec4(courseTangent, 0.0);
        vec2 direction = (delta.xy * gl_Position.w - gl_Position.xy * delta.w) * viewportSize;
        vec2 normalPx = vec2(-direction.y, direction.x) / max(length(direction), 1e-8);
        gl_Position.xy += (uv.x * 2.0 - 1.0) * 2.6 * normalPx * gl_Position.w / viewportSize;
      `);
  };
  // The course is a map annotation, not a road embedded in the mesh.
  if (routeIndex) routeMesh.renderOrder = 1;
  routeMesh.frustumCulled = false;
  scene.add(routeMesh);

  // Cull the ribbon and its arrows together. Keep a section of overlap so
  // the screen-space stroke also survives at the edges of the viewport.
  const sectionSize = 128;
  const sections = Array.from({length:Math.ceil(routeSegments/sectionSize)}, () => new THREE.Box3());
  const routeFrustum = new THREE.Frustum();
  const arrows = container.querySelector('.collaborative-route-arrows path');
  const routeProjection = new THREE.Matrix4();
  const projected = new THREE.Vector3();
  let arrowsDirty = true;
  function updateDrawRanges() {
    camera.updateMatrixWorld();
    surface.updateMatrix();
    routeProjection.multiplyMatrices(camera.projectionMatrix, camera.matrixWorldInverse).multiply(surface.matrix);
    routeFrustum.setFromProjectionMatrix(routeProjection);
    // The light can see terrain outside the camera. Keep the full shadow caster
    // for shadow updates, and clip only the colour pass on subsequent frames.
    if (terrainMesh.visible) {
      if (renderer.shadowMap.needsUpdate) terrainGeo.setDrawRange(0, Infinity);
      else clipTerrainRows(terrainGeo, cols, rows, routeFrustum.planes);
    }
    if (routeIndex) tiles.clipToView(routeFrustum.planes);
    routeMesh.updateMatrix();
    routeProjection.multiply(routeMesh.matrix);
    routeFrustum.setFromProjectionMatrix(routeProjection);
    let first = 0, last = sections.length-1;
    while (first<=last && !routeFrustum.intersectsBox(sections[first])) first++;
    while (last>=first && !routeFrustum.intersectsBox(sections[last])) last--;
    const start = Math.max(0,first-1)*sectionSize;
    const end = Math.min(routeSegments,(last+2)*sectionSize);
    ribbon.setDrawRange(6*start,first>last ? 0 : 6*(end-start));
  }
  function updateArrows(w, h, distance) {
    const positions = ribbon.attributes.position;
    // Nested anchor sets: zoom adds intermediate arrows, pan and rotation
    // never move an anchor along the line or restart spacing at a screen edge.
    const stride = 2 ** Math.max(2, Math.round(Math.log2(distance * 33000 / h)));
    let d = '';
    const start = ribbon.drawRange.start/6;
    const end = start + ribbon.drawRange.count/6;
    for (let i = Math.max(1, Math.ceil(start/stride))*stride; i < end; i += stride) {
      if (!routeFrustum.intersectsBox(sections[Math.floor(i / sectionSize)])) continue;
      projected.fromBufferAttribute(positions, 2*i).applyMatrix4(routeProjection);
      const x = (1 + projected.x)*w/2, y = (1 - projected.y)*h/2;
      if (Math.abs(projected.z)>1 || x<0 || x>w || y<0 || y>h) continue;
      if (labelNodes.some(node => node.visible && Math.abs(node.px-x)<node.wBox/2+9 && Math.abs(node.py-y)<node.hBox+14)) continue;
      const angle = heading(i, Math.min(32, stride/4), w, h);
      const u = Math.cos(angle), v = Math.sin(angle);
      const point = (along, side) => `${Math.round(x+along*u-side*v)},${Math.round(y+along*v+side*u)}`;
      d += `M${point(8,0)}L${point(-6,-6)} ${point(-3,0)} ${point(-6,6)}Z`;
    }
    arrows.setAttribute('d',d);
    if (tour) {
      const i = Math.floor(tour.index);
      const angle = heading(i, 12, w, h);
      projected.fromBufferAttribute(positions, 2*i).lerp(
        ahead.fromBufferAttribute(positions, 2*Math.min(i+1,routeSegments)), tour.index-i).applyMatrix4(routeProjection);
      head.setAttribute('transform', `translate(${(1+projected.x)*w/2} ${(1-projected.y)*h/2}) rotate(${angle*180/Math.PI})`);
      head.setAttribute('visibility', Math.abs(projected.z)<=1 ? 'visible' : 'hidden');
    }
  }
  const ahead = new THREE.Vector3();
  function heading(i, span, w, h) {
    const positions = ribbon.attributes.position;
    projected.fromBufferAttribute(positions, 2*Math.max(0,i-span)).applyMatrix4(routeProjection);
    ahead.fromBufferAttribute(positions, 2*Math.min(routeSegments,i+span)).applyMatrix4(routeProjection);
    return Math.atan2((projected.y-ahead.y)*h, (ahead.x-projected.x)*w);
  }

  const surface = new THREE.Group();
  for (const child of [...scene.children]) {
    if (!child.isLight && child !== desk && child !== frame) surface.add(child);
  }
  scene.add(surface);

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
    if (routeIndex) group.renderOrder = 2;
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
    // Do not shrink the touch target with the visible pin.
    hit.position.set(w.x, yBase + 0.30, w.z);
    hit.userData.stationNo = st.stationNo;
    scene.add(hit);
    pickTargets.push(hit);

    scene.add(group);
    stationEntries.push({
      hit, heightScale,
      st,
      elevM,
      group,
      discMat,
      colMat,
      orbMat,
      activeRing,
      floorPos: new THREE.Vector3(w.x, yBase, w.z),
      worldPos: new THREE.Vector3(w.x, yBase + 0.60 * (0.28 + 0.65 * heightScale), w.z),
    });
  }

  // DOM canvas + crisp projected HTML station labels.
  container.appendChild(renderer.domElement);
  const labelLayer = document.createElement('div');
  labelLayer.className = 'collaborative-3d-labels';
  container.appendChild(labelLayer);

  const labelNodes = [];
  for (const entry of stationEntries) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'collaborative-3d-label';
    if (entry.st.published) btn.classList.add('is-published');
    if (entry.st.finale) btn.classList.add('is-finale');
    btn.dataset.stationNo = String(entry.st.stationNo);
    btn.title = `${entry.st.name} · 海拔约 ${entry.elevM}m`;
    const numSpan = document.createElement('span');
    numSpan.className = 'collaborative-3d-num';
    numSpan.textContent = String(entry.st.historyOrder).padStart(2, '0');
    const nameSpan = document.createElement('span');
    const { groupNo, name } = entry.st;
    nameSpan.textContent = groupNo ? `${name}(${groupNo}组)` : name;
    btn.setAttribute('aria-label', `第${entry.st.historyOrder}站 ${name}${groupNo ? `，第${groupNo}组` : ''}`);
    btn.append(numSpan, nameSpan);
    btn.addEventListener('click', () => {
      applyActive(entry.st.stationNo, true);
      onSelect?.(entry.st.stationNo);
    });
    labelLayer.appendChild(btn);
    labelNodes.push({ entry, btn, wBox: 72, hBox: 24, px: 0, py: 0, visible: false });
  }

  function measureLabelBoxes() {
    // Labels outside a close-up still need the correct size after rotation.
    for (const item of labelNodes) item.btn.hidden = false;
    for (const item of labelNodes) {
      item.wBox = item.btn.offsetWidth || 72;
      item.hBox = item.btn.offsetHeight || 24;
    }
    for (const item of labelNodes) item.btn.hidden = !item.visible;
  }
  measureLabelBoxes();
  document.fonts?.ready?.then(() => {
    measureLabelBoxes();
    invalidate();
  });

  let rafId = 0, disposed = false, inViewport = true, contextLost = false;
  let redraw = true;
  function invalidate() {
    redraw = true;
    scheduleRAF();
  }

  let currentStationNo = Number(activeStationNo) || stations[0].stationNo;
  let tween = null;
  const slider = document.getElementById('collaborative-relief');
  const output = document.getElementById('collaborative-relief-value');
  const detailBtn = document.getElementById('collaborative-detail');
  const detailStatus = document.getElementById('collaborative-detail-status');
  const base = { cols, rows, geometry:terrainGeo, mesh:terrainMesh, heights:heightGrid, reliefMat, satMat, bandsMat };
  const tiles = routeIndex ? streamPyramid(routeIndex,base,surface,container,detailStatus,isTouchDevice(),scheduleRAF)
    : streamTerrain(stations,base,surface,container,detailStatus);
  let layer = 'model';
  const quality = document.getElementById('collaborative-quality');
  for (const [id, tier] of tiles.levels.entries()) {
    quality.add(new Option(`${tier.name} · 影像 ${tier.image} 米 / 高程 ${tier.elevation} 米`, String(id)));
  }
  function updateQuality() {
    tiles.setLimit(quality.value === 'auto' ? null : Number(quality.value));
    scheduleRAF();
  }
  quality.value = 'auto';
  quality.disabled = false;
  quality.addEventListener('change', updateQuality);
  let previousView = null;
  let lastScale = 0;
  const ground = (x, z) => {
    const coarse = sampleFloatGrid(heightGrid, cols, rows,
      (x / WORLD_W + 0.5) * (cols - 1), (z / WORLD_D + 0.5) * (rows - 1));
    return surface.position.y + surface.scale.y * tiles.heightAt(x, z, coarse);
  };

  function updateLayers(scale, terrainChanged) {
    arrowsDirty = true;
    lastScale = scale;
    for (const entry of stationEntries) {
      const { x, z } = entry.floorPos;
      const y = ground(x, z) + 0.015 * scale;
      const size = scale * (entry.st.stationNo === currentStationNo ? 1.24 : 1);
      entry.group.scale.set(0.55 * size, 0.60 * size, 0.55 * size);
      entry.group.position.y = entry.floorPos.y = y;
      entry.hit.scale.setScalar(scale);
      entry.hit.position.y = y + 0.30 * scale;
      entry.worldPos.y = y + size * 0.60 * (0.28 + 0.65 * entry.heightScale);
    }
    for (const decal of adaptiveDecals) decal.mat.opacity = THREE.MathUtils.smoothstep(scale, 0.25, 0.7);
    riverGroup.visible = layer !== 'cloud' && scale >= 0.25;
    // The shadow camera covers the tabletop, not individual close-up tiles.
    if (!routeIndex || scale >= 0.25) renderer.shadowMap.needsUpdate = true;

    // Zoom changes the offset of the entire line, not each post or tangent.
    routeMesh.position.y = .052 * scale;
    const vertices = ribbon.attributes.position;
    if (!terrainChanged && vertices.version) return;
    for (let i = 0; i <= routeSegments; i++) {
      const { x, y, z } = path[i];
      const height = tiles.heightAt(x, z, y);
      projected.set(x, height, z);
      if (i && i % sectionSize === 0) sections[i/sectionSize-1].expandByPoint(projected);
      if (i < routeSegments || i % sectionSize) {
        const section = sections[Math.floor(i / sectionSize)];
        if (i % sectionSize === 0) section.makeEmpty();
        section.expandByPoint(projected);
      }
      vertices.setXYZ(i * 2, x, height, z);
      vertices.setXYZ(i * 2 + 1, x, height, z);
    }
    for (let i = 0; i <= routeSegments; i++) {
      const a = Math.max(i - 1, 0), b = Math.min(i + 1, routeSegments);
      const dx = path[b].x - path[a].x, dz = path[b].z - path[a].z;
      const dy = vertices.getY(2 * b) - vertices.getY(2 * a);
      tangents.setXYZ(2 * i, dx, dy, dz);
      tangents.setXYZ(2 * i + 1, dx, dy, dz);
    }
    tangents.needsUpdate = true;
    vertices.needsUpdate = true;
  }

  function updateRelief() {
    const factor = reliefScale(slider.value);
    output.value = `${slider.value} 倍`;
    slider.setAttribute('aria-valuetext', factor === 1 / 11 ? '1 倍，真实比例' : output.value);
    container.dataset.relief = slider.value;
    surface.scale.y = factor;
    surface.position.y = 0.14 * (1 - factor);
    frame.position.y = surface.position.y - 0.35 * factor - 0.23;
    lastScale = 0;
    invalidate();
  }
  slider.addEventListener('input', updateRelief);
  updateRelief();

  function rememberView(view) {
    previousView = view;
    detailBtn.textContent = view ? '返回原视野' : '放大本站';
  }
  function toggleDetail() {
    if (previousView) {
      tweenCamera(previousView.position, previousView.target);
      rememberView(null);
      return;
    }
    const entry = stationEntries.find(e => e.st.stationNo === currentStationNo);
    if (!entry) return;
    rememberView({ position: camera.position.clone(), target: controls.target.clone() });
    const offset = camera.position.clone().sub(controls.target);
    offset.setLength(Math.min(offset.length(), routeIndex ? 0.16 : 1.12));
    tweenCamera(offset.add(entry.floorPos), entry.floorPos);
  }
  detailBtn.disabled = false;
  detailBtn.addEventListener('click', toggleDetail);

  function setContours(visible) {
    contours.value = Boolean(visible);
    // The band shader draws its own isolines at every resolution.
    contourGroup.visible = contours.value && layer !== 'bands';
    invalidate();
    return contours.value;
  }

  function setLayer(mode) {
    const on = mode === 'cloud';
    layer = mode;
    lastScale = 0;
    setContours(contours.value);
    terrainMesh.material = on ? satMat : mode === 'bands' ? bandsMat : reliefMat;
    riverGroup.visible = !on;

    if (on) {
      minorContourMat.color.setHex(0xfff5de);
      minorContourMat.opacity = 0.075;
      midContourMat.color.setHex(0xfff5de);
      midContourMat.opacity = 0.14;
      majorContourMat.color.setHex(0xfff5de);
      majorContourMat.opacity = 0.28;
      coreBorderMat.color.setHex(0xf2e6cc);
      coreBorderMat.opacity = 0.85;
      outerBorderMat.color.setHex(0xd8d0be);
      outerBorderMat.opacity = 0.38;
    } else {
      minorContourMat.color.setHex(0x8a7356);
      minorContourMat.opacity = 0.13;
      midContourMat.color.setHex(0x775f42);
      midContourMat.opacity = 0.23;
      majorContourMat.color.setHex(0x59442c);
      majorContourMat.opacity = 0.40;
      coreBorderMat.color.setHex(0x8e7453);
      coreBorderMat.opacity = 0.90;
      outerBorderMat.color.setHex(0xbcb09b);
      outerBorderMat.opacity = 0.60;
    }

    for (const d of adaptiveDecals) {
      d.mat.map = on ? d.texSat : d.texRelief;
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
    invalidate();
  }

  const play = document.getElementById('collaborative-play');
  const stop = document.getElementById('collaborative-stop');
  const legStatus = document.getElementById('collaborative-leg');
  const head = container.querySelector('.collaborative-tour-head');
  const idleText = legStatus.textContent;
  const tourOffset = new THREE.Vector3(0, 1.9, 1.3);
  const cursor = new THREE.Vector3();
  let tour = null;

  function endTour() {
    if (!tour) return;
    tour = null;
    tween = null;
    head.setAttribute('visibility', 'hidden');
    stop.hidden = true;
    play.textContent = '播放导览';
    legStatus.textContent = idleText;
    invalidate();
  }
  function arrive(index) {
    const station = stations[index];
    applyActive(station.stationNo);
    onSelect?.(station.stationNo);
    if (index === stations.length-1) {
      endTour();
      legStatus.textContent = `已到达${station.name}`;
      return;
    }
    tour.leg = index;
    tour.seconds = 0;
    tour.duration = 5 + (stops[index+1]-stops[index])/220;
    legStatus.textContent = `${station.name} → ${stations[index+1].name}`;
  }
  function toggleTour() {
    if (!tour) {
      rememberView(null);
      let start = stations.findIndex(s => s.stationNo === currentStationNo);
      if (start < 0 || start === stations.length-1) start = 0;
      const target = stationEntries[start].floorPos;
      tweenCamera(target.clone().add(tourOffset), target);
      tour = {index:stops[start], paused:false};
      arrive(start);
      stop.hidden = false;
      container.scrollIntoView({block:'nearest'});
    } else {
      tour.paused = !tour.paused;
    }
    play.textContent = tour.paused ? '继续导览' : '暂停导览';
    arrowsDirty = true;
    invalidate();
  }
  function followTour(dt) {
    const {leg, duration} = tour;
    tour.seconds += dt;
    const from = stops[leg], to = stops[leg+1];
    const t = THREE.MathUtils.smoothstep(tour.seconds, 0, duration);
    tour.index = from + (to-from)*t;
    const i = Math.floor(tour.index);
    cursor.lerpVectors(path[i], path[Math.min(i+1,to)], tour.index-i);
    // Keep the horizon steady instead of banking at every turn in a valley.
    cursor.y = ground(cursor.x, cursor.z);
    controls.target.lerp(cursor, 1-Math.exp(-dt*8));
    if (t === 1) controls.target.copy(cursor);
    camera.position.copy(controls.target).add(tourOffset);
    arrowsDirty = redraw = true;
    if (t === 1) arrive(leg+1);
  }
  play.disabled = false;
  play.addEventListener('click', toggleTour);
  stop.addEventListener('click', endTour);

  function tweenCamera(destPos, destTarget) {
    endTour();
    const start = new THREE.Spherical().setFromVector3(camera.position.clone().sub(controls.target));
    const end = new THREE.Spherical().setFromVector3(destPos.clone().sub(destTarget));
    const angle = end.theta - start.theta;
    end.theta = start.theta + Math.atan2(Math.sin(angle), Math.cos(angle));
    tween = { start, end, startTarget: controls.target.clone(), destTarget: destTarget.clone(), t: 0 };
    container.dataset.moving = 'true';
    scheduleRAF();
  }
  let interacting = false, rotating = false;
  const gestureDirection = new THREE.Quaternion();
  controls.addEventListener('start', () => {
    endTour();
    tween = null;
    interacting = true;
    gestureDirection.copy(camera.quaternion);
    scheduleRAF();
  });
  controls.addEventListener('end', () => {
    interacting = false;
    if (rotating) {
      rotating = false;
      tiles.setOrbit(false);
      redraw = true;
    }
    scheduleRAF();
  });

  function applyActive(stationNo, shouldFocus = false) {
    if (shouldFocus) {
      endTour();
      legStatus.textContent = idleText;
    }
    currentStationNo = Number(stationNo);
    for (const item of stationEntries) {
      const isActive = item.st.stationNo === currentStationNo;
      const isPub = item.st.published;
      const isFin = item.st.finale;
      item.activeRing.visible = isActive;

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
    lastScale = 0;
    if (shouldFocus) {
      const entry = stationEntries.find(e => e.st.stationNo === currentStationNo);
      if (entry) {
        const target = entry.floorPos;
        const delta = target.clone().sub(controls.target);
        tweenCamera(camera.position.clone().add(delta), target);
      }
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
    if (activePointers.size > 1 || e.button !== 0) {
      downPt = null;
      return;
    }
    downPt = { id: e.pointerId, x: e.clientX, y: e.clientY };
  };
  const onPointerMove = (e) => {
    if (e.pointerType !== 'mouse' || interacting || downPt) return;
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

  controls.touches = { ONE: THREE.TOUCH.PAN, TWO: THREE.TOUCH.DOLLY_PAN };

  const view3D = document.getElementById('collaborative-view-3d');
  const viewTop = document.getElementById('collaborative-view-top');
  const topCosine = Math.cos(controls.minPolarAngle);
  let overhead = false;
  controls.addEventListener('change', () => {
    arrowsDirty = true;
    invalidate();
  });
  const ro = new ResizeObserver(() => {
    const w = container.clientWidth, h = container.clientHeight;
    if (!w || !h || (viewport.x === w && viewport.y === h)) return;
    viewport.set(w, h);
    camera.aspect = w / h;
    controls.maxDistance = Math.max(40, defaultPosition().distanceTo(DEFAULT_TARGET));
    camera.updateProjectionMatrix();
    renderer.setSize(w, h);
    arrowsDirty = true;
    invalidate();
    measureLabelBoxes();
  });
  ro.observe(container);

  const tmpVec = new THREE.Vector3();
  const clock = new THREE.Clock();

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

    // Place the current stop first. The nearest open position is either the
    // projected point or on the edge of a label already placed. Clamp before
    // testing intersections so the viewport edge can't undo a separation.
    for (let i=0; i<visible.length; i++) {
      const item = visible[i];
      const margin = item.wBox/2 + 6;
      const x = clamp(item.px,margin,viewW-margin);
      const y = clamp(item.py,item.hBox+6,viewH-6);
      let best = Infinity;
      for (let u=-1; u<2*i && best>0; u++) {
        const a = visible[u>>1];
        const px = u<0 ? x : a.px + (u%2 ? 1 : -1)*((item.wBox+a.wBox)/2+5);
        if (px<margin || px>viewW-margin || (px-x)**2>=best) continue;
        for (let v=-1; v<2*i; v++) {
          const b = visible[v>>1];
          const py = v<0 ? y : b.py + (v%2 ? item.hBox+4 : -b.hBox-4);
          const distance = (px-x)**2+(py-y)**2;
          if (py<item.hBox+6 || py>viewH-6 || distance>=best) continue;
          let fits = true;
          for (let j=0; j<i; j++) {
            const other = visible[j];
            if (Math.abs(px-other.px)<(item.wBox+other.wBox)/2+4 &&
                py>other.py-other.hBox-3 && py-item.hBox<other.py+3) {
              fits = false;
              break;
            }
          }
          if (fits) {
            item.px = px;
            item.py = py;
            best = distance;
          }
        }
      }
    }
  }

  const orbit = new THREE.Spherical();
  function renderFrame() {
    rafId = 0;
    if (disposed || contextLost || document.hidden || !inViewport) return;
    const dt = Math.min(clock.getDelta(), 0.08);

    if (tour && !tour.paused && !tween) followTour(dt);
    if (tween && !tour?.paused) {
      tween.t = reducedMotion.matches ? 1 : Math.min(1, tween.t + dt * 1.55);
      const t = THREE.MathUtils.smoothstep(tween.t, 0, 1);
      const { start, end } = tween;
      orbit.set(THREE.MathUtils.lerp(start.radius, end.radius, t),
        THREE.MathUtils.lerp(start.phi, end.phi, t), THREE.MathUtils.lerp(start.theta, end.theta, t));
      controls.target.lerpVectors(tween.startTarget, tween.destTarget, t);
      camera.position.setFromSpherical(orbit).add(controls.target);
      if (tween.t >= 1) tween = null;
    }
    const target = controls.target;
    const distance = camera.position.distanceTo(target);
    // Dragging, reset and the tour can all change the angle without a button click.
    const top = camera.position.y - target.y >= (topCosine - 1e-6) * distance;
    if (overhead !== top) {
      overhead = top;
      syncToggleBtn(view3D, !top);
      syncToggleBtn(viewTop, top);
    }
    const moving = (tour ? !tour.paused : !!tween) ? 'true' : 'false';
    if (container.dataset.moving !== moving) container.dataset.moving = moving;
    // Clamp the focus, not the camera: users can pan to any edge without
    // losing the map, and elevation changes move the eye and pivot together.
    tmpVec.copy(target);
    target.x = clamp(target.x, -WORLD_W / 2, WORLD_W / 2);
    target.z = clamp(target.z, -WORLD_D / 2, WORLD_D / 2);
    let following = false;
    if (!tour && !tween && distance < 6) {
      const follow = 1 - THREE.MathUtils.smoothstep(distance, 3, 6);
      const delta = (ground(target.x, target.z) - target.y) * follow;
      following = Math.abs(delta) > 1e-6;
      if (following) {
        target.y += delta * Math.min(1, dt * 10);
        // At close range a height change below OrbitControls' notification
        // threshold can still shift the image several pixels.
        arrowsDirty = redraw = true;
      }
    }
    camera.position.add(target).sub(tmpVec);
    controls.update();
    if (routeIndex && interacting && !rotating && gestureDirection.angleTo(camera.quaternion)>.001) {
      rotating = true;
      tiles.setOrbit(true);
    }
    const changed = tiles.update(camera, target, distance, dt, layer, contourGroup.visible, interacting);
    if (moving === 'true' || following || changed || tiles.needsFrame) scheduleRAF();
    if (tiles.waitingForCoverage) return;
    const scale = Math.min(1, distance / 19);
    if (changed || Math.abs(scale - lastScale) > 0.0001) {
      updateLayers(scale, changed);
      redraw = true;
    }
    if (!redraw && !renderer.shadowMap.needsUpdate) return;
    redraw = false;

    if (arrowsDirty || renderer.shadowMap.needsUpdate) updateDrawRanges();
    renderer.render(scene, camera);
    if (routeIndex && (changed || container.dataset.orbit !== String(rotating))) {
      container.dataset.orbit = String(rotating);
      container.dataset.triangles = String(renderer.info.render.triangles);
    }

    const w = renderer.domElement.clientWidth || container.clientWidth;
    const h = renderer.domElement.clientHeight || container.clientHeight;
    for (const node of labelNodes) {
      tmpVec.copy(node.entry.worldPos);
      tmpVec.project(camera);
      node.visible = tmpVec.z >= -1 && tmpVec.z <= 1 && Math.abs(tmpVec.x) <= 1 && Math.abs(tmpVec.y) <= 1;
      node.btn.hidden = !node.visible;
      if (!node.visible) continue;
      const [ox, oy] = LABEL_OFFSETS[node.entry.st.stationNo] || [0, -10];
      node.px = (tmpVec.x * 0.5 + 0.5 + node.entry.st.labelDX / 1000) * w + ox;
      node.py = (-tmpVec.y * 0.5 + 0.5 + node.entry.st.labelDY / 620) * h + oy;
    }
    relaxLabels(w, h);
    if (arrowsDirty) {
      updateArrows(w,h,distance);
      arrowsDirty = false;
    }
    for (const node of labelNodes) {
      if (!node.visible) continue;
      node.btn.style.transform = `translate3d(${node.px.toFixed(1)}px, ${node.py.toFixed(1)}px, 0) translate(-50%, -100%)`;
    }
  }
  scheduleRAF();

  return {
    applyTextures,
    stopTour: endTour,
    selectStation(stationNo) {
      applyActive(stationNo, true);
    },
    getView() {
      const offset = camera.position.clone().sub(controls.target);
      return { center: controls.target.toArray(), distance: offset.length(), direction: offset.normalize().toArray() };
    },
    setView(mode) {
      const offset = camera.position.clone().sub(controls.target);
      const view = new THREE.Spherical().setFromVector3(offset);
      view.phi = mode === 'top' ? controls.minPolarAngle : 0.85;
      tweenCamera(offset.setFromSpherical(view).add(controls.target), controls.target);
    },
    rotateBy(deg) {
      endTour();
      tween = null;
      const rad = (deg * Math.PI) / 180;
      const offset = camera.position.clone().sub(controls.target);
      offset.applyAxisAngle(new THREE.Vector3(0, 1, 0), rad);
      camera.position.copy(controls.target).add(offset);
      controls.update();
    },
    zoomBy(factor) {
      endTour();
      tween = null;
      const offset = camera.position.clone().sub(controls.target);
      const len = THREE.MathUtils.clamp(offset.length() * factor, controls.minDistance, controls.maxDistance);
      offset.setLength(len);
      camera.position.copy(controls.target).add(offset);
      controls.update();
    },
    reset() {
      legStatus.textContent = idleText;
      rememberView(null);
      quality.value = 'auto';
      updateQuality();
      slider.value = slider.defaultValue;
      updateRelief();
      tweenCamera(defaultPosition(), DEFAULT_TARGET);
    },
    setTouchOrbit(on) {
      controls.touches.ONE = on ? THREE.TOUCH.ROTATE : THREE.TOUCH.PAN;
    },
    setContours,
    toggleContours() { return setContours(!contours.value); },
    setLayer,
    destroy() {
      disposed = true;
      tiles.dispose();
      slider.removeEventListener('input', updateRelief);
      quality.removeEventListener('change', updateQuality);
      detailBtn.removeEventListener('click', toggleDetail);
      endTour();
      play.disabled = true;
      play.removeEventListener('click', toggleTour);
      stop.removeEventListener('click', endTour);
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

// Keep the requested layer across failures, but report only what is rendered.
export function createTextureModes(load, render) {
  const state = { cloud: 'idle', normal: 'idle' };
  let requested = 'cloud';
  function sync() {
    const mode = requested === 'cloud' && state.cloud !== 'ready' ? 'model' : requested;
    render({ ...state, mode });
  }
  async function request(kind) {
    state[kind] = 'loading';
    try {
      await load(kind);
      state[kind] = 'ready';
    } catch {
      state[kind] = 'failed';
    }
    sync();
  }
  return {
    start() {
      request('cloud');
      request('normal');
      sync();
    },
    select(mode) {
      requested = mode;
      if (state.cloud === 'idle') return;
      if (mode === 'cloud' && state.cloud === 'failed') request('cloud');
      sync();
    },
    retry() {
      if (state.cloud === 'failed') request('cloud');
      if (state.normal === 'failed') request('normal');
      sync();
    },
  };
}

async function initRoute3DMap() {
  const viewport = document.getElementById('collaborative-map-viewport');
  const stage = document.getElementById('collaborative-map-stage');
  if (!viewport || !stage) return;

  const statusEl = document.getElementById('collaborative-map-status');
  const hintEl = document.getElementById('collaborative-map-hint');
  const layerButtons = ['cloud', 'model', 'bands'].map(mode => [mode, document.getElementById(`collaborative-mode-${mode}`)]);
  const key = document.getElementById('route-elevation-key');
  const scale = key.querySelector('.route-elevation-scale');
  for (const [min, color] of ELEVATION_BANDS) {
    const swatch = document.createElement('span');
    swatch.style.backgroundColor = color;
    const tick = document.createElement('small');
    tick.textContent = String(min);
    swatch.append(tick);
    scale.append(swatch);
  }
  const retryBtn = document.getElementById('collaborative-texture-retry');
  const textureStatus = document.getElementById('collaborative-texture-status');
  const contourBtn = document.getElementById('collaborative-toggle-contours');
  const contourNote = document.getElementById('collaborative-contour-note');
  const stations = readStations(document.querySelectorAll('.collaborative-order-btn[data-station-no]'));
  if (!stations.length) return;

  if (hintEl && window.matchMedia?.('(hover: none), (pointer: coarse)')?.matches) {
    hintEl.textContent = '单指平移 · 双指缩放 · 点击地标切站';
  }

  let activeStationNo = stations.find((s) => s.active)?.stationNo || stations[0].stationNo;
  showStatus(statusEl, '正在加载 3D 地形沙盘…');

  let controller = null;
  let contoursOn = contourBtn?.getAttribute('aria-pressed') === 'true';
  const loader = new THREE.TextureLoader();
  // Preloaded images can finish while the DEM is downloading. Attach them
  // before the first draw, without delaying the model on a slow connection.
  let early = {};
  const textures = createTextureModes(async (kind) => {
    const cloud = kind === 'cloud';
    const tex = await loader.loadAsync(cloud ? stage.dataset.satelliteUrl : stage.dataset.normalUrl);
    if (controller) controller.applyTextures(cloud ? tex : null, cloud ? null : tex);
    else if (early) early[kind] = tex;
    else tex.dispose();
  }, state => {
    if (controller) showTextures(state);
    else if (early) early.state = state;
  });
  function showTextures({ cloud, normal, mode }) {
    if (stage.dataset.mode !== mode) controller.setLayer(mode);
    Object.assign(stage.dataset, { cloud, normal, mode });
    for (const [name, button] of layerButtons) syncToggleBtn(button, mode === name);
    key.hidden = mode !== 'bands';
    const notes = [];
    if (cloud === 'loading') notes.push('正在加载云图');
    if (cloud === 'failed') notes.push('云图加载失败');
    if (normal === 'loading') notes.push('正在加载地形纹理');
    if (normal === 'failed') notes.push('地形纹理加载失败');
    textureStatus.textContent = notes.join(' · ');
    retryBtn.hidden = cloud !== 'failed' && normal !== 'failed';
  }

  window.CollaborativeMap3D = {
    stopTour() { controller?.stopTour(); },
    getView() { return controller?.getView(); },
    selectStation(stationNo) {
      activeStationNo = Number(stationNo);
      controller?.selectStation(activeStationNo);
    },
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
    setMode: textures.select,
  };

  document.getElementById('collaborative-view-3d')?.addEventListener('click', () => controller?.setView?.('3d'));
  document.getElementById('collaborative-view-top')?.addEventListener('click', () => controller?.setView?.('top'));
  document.getElementById('collaborative-rot-left')?.addEventListener('click', () => controller?.rotateBy?.(-20));
  document.getElementById('collaborative-rot-right')?.addEventListener('click', () => controller?.rotateBy?.(20));
  document.getElementById('collaborative-zoom-in')?.addEventListener('click', () => controller?.zoomBy?.(0.84));
  document.getElementById('collaborative-zoom-out')?.addEventListener('click', () => controller?.zoomBy?.(1.18));
  document.getElementById('collaborative-zoom-reset')?.addEventListener('click', () => controller?.reset?.());

  for (const [name, button] of layerButtons) button.addEventListener('click', () => textures.select(name));
  retryBtn.addEventListener('click', textures.retry);
  contourBtn?.addEventListener('click', () => window.CollaborativeMap3D.toggleContours());

  const touchOrbitBtn = document.getElementById('collaborative-touch-orbit');
  touchOrbitBtn?.addEventListener('click', () => {
    const next = touchOrbitBtn.getAttribute('aria-pressed') !== 'true';
    touchOrbitBtn.setAttribute('aria-pressed', next ? 'true' : 'false');
    touchOrbitBtn.classList.toggle('is-active', next);
    touchOrbitBtn.textContent = next ? '平移地图' : '旋转视角';
    if (hintEl) hintEl.textContent = next ? '单指旋转 · 双指缩放或平移' : '单指平移 · 双指缩放 · 点击地标切站';
    viewport.classList.toggle('is-orbit', next);
    controller?.setTouchOrbit?.(next);
  });

  try {
    textures.start();
    const [geoRes, demRes, terrainBuffer, routeIndex] = await Promise.all([
      fetch(stage.dataset.geojsonUrl),
      fetch(stage.dataset.demUrl),
      fetch(stage.dataset.terrainUrl)
        .then(res => res.ok ? res.arrayBuffer() : null)
        .catch(() => null),
      stage.dataset.routeIndex ? fetch(stage.dataset.routeIndex, {signal:AbortSignal.timeout?.(3500)})
        .then(res => res.ok ? res.json() : null).catch(() => null) : null,
    ]);
    if (!geoRes.ok) throw new Error(`GeoJSON HTTP ${geoRes.status}`);
    if (!demRes.ok) throw new Error(`DEM HTTP ${demRes.status}`);
    const [geojson, demBuf] = await Promise.all([geoRes.json(), demRes.arrayBuffer()]);
    const dem = parseDemBinary(demBuf);

    controller = mountThreeScene({
      container: stage,
      geojson,
      dem,
      terrain: resolveTerrain(terrainBuffer, dem, geojson.features || []),
      routeIndex: Array.isArray(routeIndex) && routeIndex.length ? routeIndex : null,
      stations,
      activeStationNo,
      onSelect(stationNo) {
        window.__collaborativeOnStationSelect?.(stationNo);
      },
      onContextStatus(msg, errFlag) {
        showStatus(statusEl, msg, errFlag);
      },
    });
    controller.applyTextures(early.cloud, early.normal);
    showTextures(early.state);
    early = null;
    controller.setContours(contoursOn);
    syncToggleBtn(contourBtn, contoursOn, contourNote);
    showStatus(statusEl, '');
  } catch (err) {
    early?.cloud?.dispose();
    early?.normal?.dispose();
    early = null;
    contourNote.hidden = true;
    viewport.classList.add('is-failed');
    showStatus(statusEl, `3D 沙盘未能启动：请使用下方节点栏切换站点（${err?.message || 'WebGL 不可用'}）`, true);
  }
}

if (typeof document !== 'undefined') await initRoute3DMap();
