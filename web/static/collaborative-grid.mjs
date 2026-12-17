import { BBOX, WORLD_W, WORLD_D } from './collaborative-terrain.mjs?v=4';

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
