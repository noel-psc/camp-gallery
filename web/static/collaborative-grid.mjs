const BBOX = { lonMin: 102.2, lonMax: 116.8, latMin: 30.8, latMax: 39.2 };
const COS_MID_LAT = Math.cos((35.0 * Math.PI) / 180);
const WORLD_W = 24.0;
const WORLD_D = WORLD_W * ((BBOX.latMax - BBOX.latMin) / ((BBOX.lonMax - BBOX.lonMin) * COS_MID_LAT));

const METRES_ACROSS = (BBOX.lonMax - BBOX.lonMin) * 111320 * COS_MID_LAT;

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

function clamp(v, lo, hi) {
  return Math.max(lo, Math.min(hi, v));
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

export { BBOX, WORLD_W, WORLD_D, METRES_ACROSS, clamp, parseDemBinary, sampleFloatGrid, STATION_GEO };

// Grid boundaries coincide with 640 x 448 overview vertices. Final row/column
// are clipped to the map, never stretched or extended beyond its footprint.
// The widest 4-cell patch on this route spans 8.66 km. Keep exactly
// two child images across each parent, independent of the DEM density.
const levels = [null, [24, 544, 11], [8, 348, 26], [4, 174, 78]];
export const across = 639;
export const down = 447;
const dx = (BBOX.lonMax - BBOX.lonMin) / across;
const dy = (BBOX.latMax - BBOX.latMin) / down;

export function atCell(level, c, r) {
  const size = levels[level][0];
  return `${level}/${Math.floor(c / size)}/${Math.floor(r / size)}`;
}

export function region(id) {
  const [level, x, y] = id.split('/').map(Number);
  const [size, pixels, density] = levels[level];
  const c0 = x * size, r0 = y * size;
  const c1 = Math.min(c0 + size, across), r1 = Math.min(r0 + size, down);
  const bbox = [BBOX.lonMin + c0 * dx, BBOX.latMax - r1 * dy,
    BBOX.lonMin + c1 * dx, BBOX.latMax - r0 * dy];
  return { id, level, x, y, bbox, pixels, samples: size * density + 1, c0, c1, r0, r1,
    width: (c1 - c0) * WORLD_W / across, depth: (r1 - r0) * WORLD_D / down };
}

export function cell(lon, lat) {
  return [(lon - BBOX.lonMin) / dx, (BBOX.latMax - lat) / dy];
}
