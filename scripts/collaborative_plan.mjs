import { mkdirSync, writeFileSync } from 'node:fs';
import { CatmullRomCurve3 } from '../web/static/vendor/three.module.min.mjs';
import { readStations, buildCorridorLonLatPoints } from '../web/static/collaborative-map-three.mjs';
import { across, down, region, cell, atCell } from '../web/static/collaborative-grid.mjs';

// Follow the illustrated route, including bends, not the chords between pins.
export function planRoute() {
  const stations = readStations([1,2,3,4,6,5,7,8,9,10].map((stationNo, i) => ({
    dataset: { stationNo, historyOrder: i + 1 }, classList: { contains: () => false },
  })));
  const points = buildCorridorLonLatPoints(stations);
  const curve = new CatmullRomCurve3(points, false, 'centripetal');
  curve.arcLengthDivisions = 4096;
  const route = curve.getSpacedPoints(4096);
  const sites = stations.map(({lon,lat}) => [lon,lat]);
  const pivots = sites.map(([lon,lat]) => points.findIndex(p => p.x === lon && p.y === lat));
  const midpoints = pivots.slice(1).map((p, i) => {
    const v = curve.getPoint((p + pivots[i]) / (2 * (points.length - 1)));
    return [v.x, v.y];
  });
  const tiles = new Map();
  const include = id => {
    if (tiles.has(id)) return;
    const tile = region(id);
    tiles.set(id, tile);
    if (tile.level > 1) include(atCell(tile.level - 1, tile.c0, tile.r0));
  };
  for (const p of [...midpoints, ...sites]) include(atCell(3, ...cell(...p)));
  // Even in the north, a base cell spans >1.9 km. Add a half-sample
  // margin for the polyline spacing; include cells touching the buffer.
  const radii = [[3,5],[2,20]];
  for (const {x,y} of route) {
    const [c,r] = cell(x,y);
    for (const [level, km] of radii) {
      const d = (km + 0.4) / 1.9;
      for (let i = Math.floor(c-d); i <= c+d; i++) {
        for (let j = Math.floor(r-d); j <= r+d; j++) include(atCell(level,i,j));
      }
    }
  }
  for (let c = 0; c < across; c += 24) for (let r = 0; r < down; r += 24) include(atCell(1,c,r));
  let kilometres = 0;
  for (let i = 1; i < route.length; i++) {
    const a = route[i-1], b = route[i];
    kilometres += 111.32 * Math.hypot((a.x-b.x)*Math.cos(b.y*Math.PI/180),a.y-b.y);
  }
  return { sites, midpoints, kilometres, tiles: Array.from(tiles.values()) };
}

if (import.meta.main) {
  const out = process.argv[2];
  if (!out) throw new Error('Specify the output directory');
  const plan = planRoute();
  mkdirSync(out, { recursive: true });
  writeFileSync(`${out}/plan.json`, JSON.stringify(plan));
  writeFileSync(new URL('../web/static/map-route-v1.json', import.meta.url), JSON.stringify(plan.tiles.map(t => t.id).sort()) + '\n');
  console.log('Illustrative route (km)', plan.kilometres.toFixed(1));
  for (const level of [1,2,3]) {
    const group = plan.tiles.filter(t => t.level === level);
    console.log('Level', level, group.length, 'tiles;', group[0].pixels, 'image;', group[0].samples, 'DEM');
  }
}
