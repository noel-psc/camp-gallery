import * as THREE from './vendor/three.module.min.mjs';
import { OrbitControls } from './vendor/OrbitControls.mjs';

const BBOX = { lonMin: 102.2, lonMax: 116.8, latMin: 30.8, latMax: 39.2 };
const COS_MID_LAT = Math.cos((35.0 * Math.PI) / 180);
const WORLD_W = 24.0;
const WORLD_D = WORLD_W * ((BBOX.latMax - BBOX.latMin) / ((BBOX.lonMax - BBOX.lonMin) * COS_MID_LAT));

const STATION_GEO = {
  1: { lon: 114.62, lat: 31.83, defX: 845, defY: 495 }, // 何家冲 (河南罗山)
  2: { lon: 113.10, lat: 33.43, defX: 755, defY: 435 }, // 独树镇 (河南方城)
  3: { lon: 110.52, lat: 33.63, defX: 620, defY: 425 }, // 庾家河 (陕西丹凤)
  4: { lon: 106.30, lat: 33.91, defX: 425, defY: 470 }, // 两当 (甘肃两当)
  5: { lon: 106.21, lat: 35.67, defX: 340, defY: 255 }, // 六盘山 (宁夏隆德，历史第6站)
  6: { lon: 105.73, lat: 35.52, defX: 230, defY: 345 }, // 静宁 (甘肃静宁，历史第5站)
  7: { lon: 107.55, lat: 35.25, defX: 490, defY: 315 }, // 四坡村 (陕甘沿线)
  8: { lon: 106.79, lat: 35.16, defX: 385, defY: 370 }, // 安口窑 (甘肃华亭)
  9: { lon: 108.77, lat: 36.82, defX: 545, defY: 200 }, // 永宁山 (陕西志丹)
  10: { lon: 110.02, lat: 37.25, defX: 660, defY: 165 }, // 永坪 (陕西延川，终点)
};

const PROVINCE_STYLES = {
  '河南省': { fill: 0xefe7d6, top: 0.62, border: 0xb79f7d, font: '#6F5F4A' },
  '陕西省': { fill: 0xf7f1e3, top: 0.78, border: 0xaf9672, font: '#655642' },
  '甘肃省': { fill: 0xece2ce, top: 0.92, border: 0xb59c78, font: '#6A5B47' },
  '宁夏回族自治区': { fill: 0xe6dcc6, top: 0.96, border: 0xac926d, font: '#655642' },
};

const LABEL_OFFSETS = {
  5: [0, -18],   // 六盘山
  6: [-34, 4],   // 静宁
  7: [34, 6],    // 四坡村
  8: [-28, 18],  // 安口窑
  9: [-24, -6],  // 永宁山
  10: [34, -8],  // 永坪
};

const RIVERS = [
  {
    width: 0.13,
    pts: [
      [103.5, 36.02], [104.25, 36.55], [105.6, 37.55], [106.7, 38.7],
      [110.75, 39.05], [110.48, 37.45], [110.25, 35.65], [110.28, 34.62],
      [111.55, 34.78], [113.5, 34.92], [115.1, 35.45], [116.5, 36.2],
    ],
  },
  {
    width: 0.08,
    pts: [
      [104.5, 35.05], [105.7, 34.58], [107.1, 34.37], [108.95, 34.42], [110.25, 34.60],
    ],
  },
  {
    width: 0.08,
    pts: [
      [106.35, 33.15], [107.8, 33.05], [109.1, 32.68], [110.8, 32.55], [112.15, 32.02], [113.8, 31.1],
    ],
  },
  {
    width: 0.075,
    pts: [
      [113.3, 32.38], [114.2, 32.22], [115.2, 32.32], [116.5, 32.55],
    ],
  },
];

const MOUNTAIN_RANGES = [
  { pts: [[106.8, 33.92], [107.4, 33.98], [108.1, 33.88], [108.85, 33.86], [109.5, 33.85], [110.1, 33.98]], scale: 0.48 },
  { pts: [[106.1, 35.38], [106.22, 35.68], [106.18, 35.98], [106.05, 36.28]], scale: 0.42 },
  { pts: [[104.2, 33.6], [104.9, 33.68], [105.6, 33.78]], scale: 0.45 },
  { pts: [[111.5, 33.75], [112.2, 33.6], [114.3, 31.55], [115.1, 31.42], [115.8, 31.25]], scale: 0.36 },
];

const TERRAIN_DECALS = [
  { text: '秦岭', lon: 108.55, lat: 33.55, color: '#847661', width: 2.1, height: 0.78, dy: 0.05 },
  { text: '黄河', lon: 111.75, lat: 35.12, color: '#5A7B85', width: 2.1, height: 0.78, dy: 0.05 },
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

function findProvinceAt(lon, lat, features) {
  for (const feat of features) {
    const geom = feat.geometry;
    if (!geom) continue;
    const polys = geom.type === 'Polygon' ? [geom.coordinates] : geom.coordinates;
    for (const poly of polys) {
      if (poly.length && pointInRing(lon, lat, poly[0])) {
        let inHole = false;
        for (let h = 1; h < poly.length; h++) {
          if (pointInRing(lon, lat, poly[h])) {
            inHole = true;
            break;
          }
        }
        if (!inHole) return feat.properties?.name || '';
      }
    }
  }
  return '';
}

function elevationAt(lon, lat, features) {
  const name = findProvinceAt(lon, lat, features);
  return PROVINCE_STYLES[name]?.top ?? 0.34;
}

function buildProvinceShape(rings) {
  const shape = new THREE.Shape();
  rings[0].forEach(([lon, lat], idx) => {
    const p = lonLatToWorld(lon, lat);
    if (idx === 0) shape.moveTo(p.x, -p.z);
    else shape.lineTo(p.x, -p.z);
  });
  for (let h = 1; h < rings.length; h++) {
    const hole = new THREE.Path();
    rings[h].forEach(([lon, lat], idx) => {
      const p = lonLatToWorld(lon, lat);
      if (idx === 0) hole.moveTo(p.x, -p.z);
      else hole.lineTo(p.x, -p.z);
    });
    shape.holes.push(hole);
  }
  return shape;
}

function makeSurfaceDecal(text, colorHex, fontPx = 42, spaced = true) {
  const cvs = document.createElement('canvas');
  cvs.width = 256;
  cvs.height = 96;
  const ctx = cvs.getContext('2d');
  ctx.clearRect(0, 0, cvs.width, cvs.height);
  ctx.font = `600 ${fontPx}px "PingFang SC", "Noto Serif SC", "Microsoft YaHei", sans-serif`;
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  ctx.lineWidth = 6;
  ctx.strokeStyle = 'rgba(255, 252, 246, 0.78)';
  const display = spaced ? text.split('').join(' ') : text;
  ctx.strokeText(display, 128, 48);
  ctx.fillStyle = colorHex;
  ctx.fillText(display, 128, 48);
  const tex = new THREE.CanvasTexture(cvs);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.anisotropy = 4;
  return tex;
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

function mountThreeScene({ container, geojson, stations, activeStationNo, onSelect }) {
  const disposables = [];
  const trackGeo = (g) => { disposables.push(g); return g; };
  const trackMat = (m) => { disposables.push(m); return m; };
  const trackTex = (t) => { disposables.push(t); return t; };

  const width = container.clientWidth || 760;
  const height = container.clientHeight || 540;

  const renderer = new THREE.WebGLRenderer({ antialias: true, powerPreference: 'high-performance' });
  renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
  renderer.setSize(width, height);
  renderer.shadowMap.enabled = true;
  renderer.shadowMap.type = THREE.PCFSoftShadowMap;
  renderer.toneMapping = THREE.ACESFilmicToneMapping;
  renderer.toneMappingExposure = 1.04;

  const scene = new THREE.Scene();
  scene.background = new THREE.Color(0xf3ece0);
  scene.fog = new THREE.Fog(0xf3ece0, 34, 66);

  const camera = new THREE.PerspectiveCamera(35, width / height, 0.5, 140);
  const DEFAULT_CAM = new THREE.Vector3(1.5, 16.2, 18.0);
  const DEFAULT_TARGET = new THREE.Vector3(0.0, 0.55, 0.25);
  camera.position.copy(DEFAULT_CAM);

  const controls = new OrbitControls(camera, renderer.domElement);
  controls.target.copy(DEFAULT_TARGET);
  controls.enableDamping = true;
  controls.dampingFactor = 0.075;
  controls.enablePan = true;
  controls.screenSpacePanning = false;
  controls.minDistance = 10;
  controls.maxDistance = 40;
  controls.minPolarAngle = 0.12;
  controls.maxPolarAngle = Math.PI * 0.44;
  controls.update();

  // Warm museum sand-table lighting.
  scene.add(new THREE.HemisphereLight(0xfffdf8, 0xd8cab3, 1.05));

  const sun = new THREE.DirectionalLight(0xfff6e8, 1.42);
  sun.position.set(14, 22, 13);
  sun.castShadow = true;
  sun.shadow.mapSize.set(2048, 2048);
  sun.shadow.camera.near = 4;
  sun.shadow.camera.far = 55;
  sun.shadow.camera.left = -16;
  sun.shadow.camera.right = 16;
  sun.shadow.camera.top = 13;
  sun.shadow.camera.bottom = -13;
  sun.shadow.bias = -0.0005;
  scene.add(sun);

  const rim = new THREE.DirectionalLight(0xdce6e0, 0.45);
  rim.position.set(-14, 10, -14);
  scene.add(rim);

  // Table apron / solid beveled sand-table frame.
  const frame = new THREE.Mesh(
    trackGeo(new THREE.BoxGeometry(WORLD_W + 0.9, 0.8, WORLD_D + 0.9)),
    trackMat(new THREE.MeshStandardMaterial({ color: 0xd9ceba, roughness: 0.88, metalness: 0.04 }))
  );
  frame.position.set(0, -0.41, 0);
  frame.receiveShadow = true;
  scene.add(frame);

  const desk = new THREE.Mesh(
    trackGeo(new THREE.PlaneGeometry(90, 90)),
    trackMat(new THREE.MeshStandardMaterial({ color: 0xf3ece0, roughness: 0.96 }))
  );
  desk.rotation.x = -Math.PI / 2;
  desk.position.y = -0.82;
  desk.receiveShadow = true;
  scene.add(desk);

  const features = geojson.features || [];

  // Extrude real clipped provinces.
  for (const feat of features) {
    const props = feat.properties || {};
    const name = props.name || '';
    const isCore = Boolean(props.core);
    const style = PROVINCE_STYLES[name];
    const depth = isCore ? style.top : 0.34;
    const fillHex = isCore ? style.fill : 0xe8e0cf;
    const borderHex = isCore ? style.border : 0xd0c4ae;

    const geom = feat.geometry;
    if (!geom) continue;
    const polys = geom.type === 'Polygon' ? [geom.coordinates] : geom.coordinates;

    const plateMat = trackMat(new THREE.MeshStandardMaterial({
      color: fillHex,
      roughness: isCore ? 0.78 : 0.9,
      metalness: 0.03,
    }));
    const sideMat = trackMat(new THREE.MeshStandardMaterial({
      color: isCore ? 0xd9ccb5 : 0xd5cbb8,
      roughness: 0.88,
      metalness: 0.04,
    }));
    const borderMat = trackMat(new THREE.LineBasicMaterial({
      color: borderHex,
      transparent: true,
      opacity: isCore ? 0.92 : 0.65,
    }));

    for (const poly of polys) {
      if (!poly.length || poly[0].length < 4) continue;
      const shape = buildProvinceShape(poly);
      const extrude = trackGeo(new THREE.ExtrudeGeometry(shape, {
        depth,
        bevelEnabled: true,
        bevelThickness: isCore ? 0.035 : 0.015,
        bevelSize: isCore ? 0.028 : 0.015,
        bevelSegments: 2,
        curveSegments: 1,
      }));
      const mesh = new THREE.Mesh(extrude, [plateMat, sideMat]);
      mesh.rotation.x = -Math.PI / 2;
      mesh.castShadow = isCore;
      mesh.receiveShadow = true;
      scene.add(mesh);

      const linePts = poly[0].map(([lon, lat]) => {
        const w = lonLatToWorld(lon, lat);
        return new THREE.Vector3(w.x, depth + (isCore ? 0.04 : 0.018), w.z);
      });
      scene.add(new THREE.Line(trackGeo(new THREE.BufferGeometry().setFromPoints(linePts)), borderMat));
    }

    if (isCore && Array.isArray(props.cp)) {
      const p = lonLatToWorld(props.cp[0], props.cp[1]);
      const tex = trackTex(makeSurfaceDecal(props.shortName || name, style.font, 42, true));
      const decal = new THREE.Mesh(
        trackGeo(new THREE.PlaneGeometry(2.5, 0.94)),
        trackMat(new THREE.MeshBasicMaterial({ map: tex, transparent: true, depthWrite: false }))
      );
      decal.rotation.x = -Math.PI / 2;
      decal.position.set(p.x, depth + 0.045, p.z);
      scene.add(decal);
    }
  }

  // Glossy celadon-slate 3D river ribbons.
  const riverMat = trackMat(new THREE.MeshStandardMaterial({
    color: 0x8eb3bf,
    roughness: 0.25,
    metalness: 0.08,
  }));
  for (const river of RIVERS) {
    const pts = river.pts.map(([lon, lat]) => {
      const w = lonLatToWorld(lon, lat);
      return new THREE.Vector3(w.x, elevationAt(lon, lat, features) + 0.048, w.z);
    });
    const curve = new THREE.CatmullRomCurve3(pts, false, 'catmullrom', 0.45);
    const mesh = new THREE.Mesh(
      trackGeo(new THREE.TubeGeometry(curve, 64, river.width * 0.55, 6, false)),
      riverMat
    );
    mesh.scale.set(1, 0.28, 1);
    mesh.position.y = 0.015;
    mesh.receiveShadow = true;
    scene.add(mesh);
  }

  // Subtle surface geographic labels (秦岭 / 黄河).
  for (const item of TERRAIN_DECALS) {
    const p = lonLatToWorld(item.lon, item.lat);
    const y = elevationAt(item.lon, item.lat, features) + item.dy;
    const tex = trackTex(makeSurfaceDecal(item.text, item.color, 34, false));
    const mesh = new THREE.Mesh(
      trackGeo(new THREE.PlaneGeometry(item.width, item.height)),
      trackMat(new THREE.MeshBasicMaterial({ map: tex, transparent: true, depthWrite: false }))
    );
    mesh.rotation.x = -Math.PI / 2;
    mesh.position.set(p.x, y, p.z);
    scene.add(mesh);
  }

  // Faceted topographic mountain clusters (秦岭 / 六盘山 / 大别山).
  const peakBaseGeo = trackGeo(new THREE.ConeGeometry(0.45, 0.72, 5));
  const peakMat = trackMat(new THREE.MeshStandardMaterial({
    color: 0xddd2bd,
    roughness: 0.9,
    flatShading: true,
  }));
  for (const range of MOUNTAIN_RANGES) {
    range.pts.forEach(([lon, lat], idx) => {
      const w = lonLatToWorld(lon, lat);
      const yBase = elevationAt(lon, lat, features) + 0.03;
      const offsets = [
        [0, 0, 1.0],
        [-0.24, 0.16, 0.74],
        [0.26, -0.15, 0.78],
      ];
      offsets.forEach(([ox, oz, s], subIdx) => {
        const peak = new THREE.Mesh(peakBaseGeo, peakMat);
        const hScale = range.scale * s * (0.85 + ((idx + subIdx) % 3) * 0.12);
        peak.scale.set(1.25 * s, hScale, 1.05 * s);
        peak.rotation.y = idx * 0.9 + subIdx * 1.4;
        peak.position.set(w.x + ox, yBase + (0.36 * hScale) * 0.5, w.z + oz);
        peak.castShadow = true;
        peak.receiveShadow = true;
        scene.add(peak);
      });
    });
  }

  // Long March elevated 3D vermilion route tube in exact historyOrder.
  const routeVectors = stations.map((st) => {
    const w = lonLatToWorld(st.lon, st.lat);
    return new THREE.Vector3(w.x, elevationAt(st.lon, st.lat, features) + 0.24, w.z);
  });
  const routeCurve = new THREE.CatmullRomCurve3(routeVectors, false, 'catmullrom', 0.38);
  const routeMesh = new THREE.Mesh(
    trackGeo(new THREE.TubeGeometry(routeCurve, 140, 0.068, 10, false)),
    trackMat(new THREE.MeshStandardMaterial({ color: 0xbc3834, roughness: 0.42, metalness: 0.12 }))
  );
  routeMesh.castShadow = true;
  scene.add(routeMesh);

  const routeShadowCurve = new THREE.CatmullRomCurve3(
    routeCurve.getPoints(120).map((v) => new THREE.Vector3(v.x, v.y - 0.17, v.z))
  );
  const routeShadow = new THREE.Mesh(
    trackGeo(new THREE.TubeGeometry(routeShadowCurve, 100, 0.085, 6, false)),
    trackMat(new THREE.MeshBasicMaterial({ color: 0xd99e95, transparent: true, opacity: 0.55 }))
  );
  routeShadow.scale.set(1, 0.2, 1);
  scene.add(routeShadow);

  const pulseMesh = new THREE.Mesh(
    trackGeo(new THREE.SphereGeometry(0.145, 16, 16)),
    trackMat(new THREE.MeshBasicMaterial({ color: 0xf0c24b }))
  );
  scene.add(pulseMesh);

  // Sculptural 3D station markers + generous picking spheres.
  const pickTargets = [];
  const stationEntries = [];
  const pickGeo = trackGeo(new THREE.SphereGeometry(0.68, 10, 10));
  const pickMat = trackMat(new THREE.MeshBasicMaterial({ visible: false }));
  const pedestalGeo = trackGeo(new THREE.CylinderGeometry(0.11, 0.19, 0.56, 16));
  const headGeo = trackGeo(new THREE.SphereGeometry(0.22, 18, 18));
  const discGeo = trackGeo(new THREE.CylinderGeometry(0.32, 0.34, 0.06, 20));
  const finaleRingGeo = trackGeo(new THREE.TorusGeometry(0.42, 0.036, 10, 28));
  const activeRingGeo = trackGeo(new THREE.RingGeometry(0.38, 0.5, 28));

  for (const st of stations) {
    const w = lonLatToWorld(st.lon, st.lat);
    const yBase = elevationAt(st.lon, st.lat, features) + 0.04;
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
        opacity: 0.78,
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
    const numSpan = document.createElement('span');
    numSpan.className = 'hl-3d-num';
    numSpan.textContent = String(entry.st.historyOrder).padStart(2, '0');
    const nameSpan = document.createElement('span');
    nameSpan.textContent = entry.st.name;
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

  let currentStationNo = Number(activeStationNo) || stations[0].stationNo;
  let tween = null;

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
  }
  applyActive(currentStationNo, false);

  // Pointer picking without stealing drag gestures.
  const raycaster = new THREE.Raycaster();
  const pointerNDC = new THREE.Vector2();
  let downPt = null;

  const onPointerDown = (e) => {
    downPt = { x: e.clientX, y: e.clientY };
  };
  const onPointerMove = (e) => {
    const rect = renderer.domElement.getBoundingClientRect();
    pointerNDC.x = ((e.clientX - rect.left) / rect.width) * 2 - 1;
    pointerNDC.y = -((e.clientY - rect.top) / rect.height) * 2 + 1;
    raycaster.setFromCamera(pointerNDC, camera);
    const hits = raycaster.intersectObjects(pickTargets, false);
    renderer.domElement.classList.toggle('is-hover-pin', hits.length > 0);
  };
  const onPointerUp = (e) => {
    if (!downPt) return;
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

  let touchOrbitOn = false;
  function applyTouchMode() {
    const isCoarse = window.matchMedia?.('(pointer: coarse)')?.matches;
    if (!isCoarse || touchOrbitOn) {
      controls.touches = { ONE: THREE.TOUCH.ROTATE, TWO: THREE.TOUCH.DOLLY_PAN };
    } else {
      controls.touches = { ONE: THREE.TOUCH.PAN, TWO: THREE.TOUCH.DOLLY_PAN };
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

  function relaxLabels(viewW, viewH) {
    const visible = labelNodes.filter((n) => n.visible);
    // Keep active node settled first so its label yields last.
    visible.sort((a, b) => Number(b.entry.st.stationNo === currentStationNo) - Number(a.entry.st.stationNo === currentStationNo));

    const padX = 6;
    const padY = 4;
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
            const bFixed = false;
            const aFixed = a.entry.st.stationNo === currentStationNo;
            if (overlapY <= overlapX) {
              const dirY = dy >= 0 ? 1 : -1;
              if (aFixed) {
                b.py += dirY * overlapY;
              } else if (!bFixed) {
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
        n.py = clamp(n.py, n.hBox + 10, viewH - 10);
      }
    }
  }

  function renderFrame() {
    if (disposed) return;
    rafId = window.requestAnimationFrame(renderFrame);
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
  renderFrame();

  return {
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
    destroy() {
      disposed = true;
      window.cancelAnimationFrame(rafId);
      ro.disconnect();
      renderer.domElement.removeEventListener('pointerdown', onPointerDown);
      renderer.domElement.removeEventListener('pointermove', onPointerMove);
      renderer.domElement.removeEventListener('pointerup', onPointerUp);
      controls.dispose();
      for (const item of disposables) item?.dispose?.();
      renderer.dispose();
      renderer.domElement.remove();
      labelLayer.remove();
    },
  };
}

async function initRoute3DMap() {
  const viewport = document.getElementById('hl-map-viewport');
  const stage = document.getElementById('hl-map-stage');
  if (!viewport || !stage) return;

  const statusEl = document.getElementById('hl-map-status');
  const stations = readStations();
  if (!stations.length) return;

  const activeStationNo = stations.find((s) => s.active)?.stationNo || stations[0].stationNo;
  showStatus(statusEl, '正在加载 3D 地形沙盘…');

  let controller = null;
  window.HLMap3D = {
    selectStation(stationNo) { controller?.selectStation?.(stationNo); },
    setView(mode) { controller?.setView?.(mode); },
    rotateBy(deg) { controller?.rotateBy?.(deg); },
    zoomBy(factor) { controller?.zoomBy?.(factor); },
    reset() { controller?.reset?.(); },
    setTouchOrbit(on) { controller?.setTouchOrbit?.(on); },
  };

  document.getElementById('hl-view-3d')?.addEventListener('click', () => controller?.setView?.('3d'));
  document.getElementById('hl-view-top')?.addEventListener('click', () => controller?.setView?.('top'));
  document.getElementById('hl-rot-left')?.addEventListener('click', () => controller?.rotateBy?.(-20));
  document.getElementById('hl-rot-right')?.addEventListener('click', () => controller?.rotateBy?.(20));
  document.getElementById('hl-zoom-in')?.addEventListener('click', () => controller?.zoomBy?.(0.84));
  document.getElementById('hl-zoom-out')?.addEventListener('click', () => controller?.zoomBy?.(1.18));
  document.getElementById('hl-zoom-reset')?.addEventListener('click', () => controller?.reset?.());

  const touchOrbitBtn = document.getElementById('hl-touch-orbit');
  touchOrbitBtn?.addEventListener('click', () => {
    const next = touchOrbitBtn.getAttribute('aria-pressed') !== 'true';
    touchOrbitBtn.setAttribute('aria-pressed', next ? 'true' : 'false');
    touchOrbitBtn.textContent = next ? '退出旋转' : '旋转视角';
    viewport.classList.toggle('is-orbit', next);
    controller?.setTouchOrbit?.(next);
  });

  try {
    const res = await fetch(stage.dataset.geojsonUrl);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const geojson = await res.json();
    controller = mountThreeScene({
      container: stage,
      geojson,
      stations,
      activeStationNo,
      onSelect(stationNo) {
        window.__hlOnStationSelect?.(stationNo);
      },
    });
    showStatus(statusEl, '');
  } catch (err) {
    showStatus(statusEl, `3D 沙盘加载失败：${err?.message || '请使用下方节点栏切换站点'}`, true);
  }
}

initRoute3DMap();
