import { across, down } from './collaborative-grid.mjs?v=2';
import { WORLD_W, WORLD_D, HEIGHT_SCALE, sampleHypsometricRGB, sampleFloatGrid } from './collaborative-terrain.mjs?v=4';
import { coverPatch } from './collaborative-detail.mjs?v=8';
import { BufferAttribute, BufferGeometry, Color } from './vendor/three.module.min.mjs';

const world = { level:0, c0:0, r0:0, c1:across, r1:down };
const tint = new Color();

// Only the triangle list changes during orbit. Share positions, normals and
// UVs; never build a second elevation field or change the imagery survey.
function orbitGeometry(tile) {
  const source = tile.geometry;
  const cols = tile.cols ?? tile.bounds.samples, rows = tile.rows ?? cols;
  // L2 quadrants span 104 cells; other survey cutouts can start every
  // four cells. Never step across an edge of a finer child.
  const step = tile.bounds?.level === 2 ? 8 : 4;
  const w = cols-1, h = rows-1;
  const count = Math.ceil(w/step)*Math.ceil(h/step);
  let geo = tile.orbit;
  if (!geo) {
    geo = tile.orbit = new BufferGeometry();
    for (const [name,attr] of Object.entries(source.attributes)) geo.setAttribute(name,attr);
    // Boundary cells fan out to every original post, including cutouts.
    const capacity = 2*count + 4*(w+h) + 4*step*Math.ceil((w+h)/step)*6;
    geo.setIndex(new BufferAttribute(new Uint32Array(3*capacity),1));
  }
  geo.boundingSphere = source.boundingSphere;
  if (tile.orbitVersion === source.index.version) return geo;
  const full = source.index.array, out = geo.index.array;
  const missing = (x,y)=>x<0 || x>=w || y<0 || y>=h || full[6*(y*w+x)+1]===0;
  let offset = 0;
  function triangle(a,b,c) {
    out[offset++]=a; out[offset++]=b; out[offset++]=c;
  }
  // All nested survey footprints are multiples of four cells, including
  // L1→L3. The last clipped world row and column are three cells wide.
  for (let y=0;y<h;y+=step) for (let x=0;x<w;x+=step) {
    if (missing(x,y)) continue;
    const dx = Math.min(step,w-x), dy = Math.min(step,h-y);
    const a=y*cols+x, b=a+dy*cols, c=b+dx, d=a+dx;
    const left=missing(x-1,y), bottom=missing(x,y+dy);
    const right=missing(x+dx,y), top=missing(x,y-1);
    if (!(left || bottom || right || top)) {
      triangle(a,b,d); triangle(b,c,d);
      continue;
    }
    const mid = a+Math.floor(dy/2)*cols+Math.floor(dx/2);
    for (let i=a, s=left?cols:dy*cols;i<b;i+=s) triangle(mid,i,i+s);
    for (let i=b, s=bottom?1:dx;i<c;i+=s) triangle(mid,i,i+s);
    for (let i=c, s=right?cols:dy*cols;i>d;i-=s) triangle(mid,i,i-s);
    for (let i=d, s=top?1:dx;i>a;i-=s) triangle(mid,i,i-s);
  }
  geo.setDrawRange(0,offset);
  geo.index.needsUpdate=true;
  tile.orbitVersion=source.index.version;
  return geo;
}

export function orbitMesh(tile, rotating) {
  if (!tile.geometry) return;
  tile.mesh.geometry = rotating && tile.mesh.visible ? orbitGeometry(tile) : tile.geometry;
}

// A parent may keep three quadrants while the fourth is refined. Cut the
// triangles out of its actual index buffer, not a second coplanar overlay.
function cut(tile, children) {
  const b = tile.bounds;
  const cols = b.samples ?? tile.cols;
  const x = (cols-1)/(b.c1-b.c0), y = ((b.samples ?? tile.rows)-1)/(b.r1-b.r0);
  const holes = tile.holes ?? new Map();
  for (const [id,rect] of holes) {
    if (children.some(child => child.id === id)) continue;
    coverPatch(tile.geometry,cols,rect,false);
    holes.delete(id);
  }
  for (const child of children) {
    if (holes.has(child.id)) continue;
    const rect = { c0:(child.c0-b.c0)*x, c1:(child.c1-b.c0)*x,
      r0:(child.r0-b.r0)*y, r1:(child.r1-b.r0)*y };
    holes.set(child.id,rect);
    coverPatch(tile.geometry,cols,rect,true);
  }
  tile.holes = holes;
}

// The same spatial lookup drives picking, route elevation and edge stitching.
// Four overview cells are the smallest independently replaceable square.
const stride = Math.ceil(across/4);
export function tileAt(tiles,c,r) {
  return tiles[Math.floor(r/4)*stride + Math.floor(c/4)];
}

function neighbours(tile, owners, background) {
  const {c0,r0,c1,r1} = tile.bounds;
  const side = [];
  // A coarse neighbour can also be the parent beneath this tile. Its full
  // rectangle would incorrectly pull all four fine edges down onto the parent.
  function add(c,r) {
    if (c<0 || r<0 || c>=across || r>=down) return;
    const other = tileAt(owners,c,r) ?? background;
    if (!other || other.bounds.level >= tile.bounds.level) return;
    const x = Math.floor(c/4)*4, y = Math.floor(r/4)*4;
    side.push({other, x0:Math.max(c0,x), x1:Math.min(c1,x+4),
      y0:Math.max(r0,y), y1:Math.min(r1,y+4)});
  }
  for (let c=c0-4;c<=c1;c+=4) { add(c,r0-1); add(c,r1); }
  for (let r=r0;r<r1;r+=4) { add(c0-1,r); add(c1,r); }
  return side.sort((a,b)=>a.other.bounds.level-b.other.bounds.level);
}

// 78, 26 and 11 posts per cell are not all integer multiples. Move the
// nearest fine post onto every coarse knot, so no triangle spans a bend.
function align(value, start, coarse, fine) {
  if (Number.isInteger(fine/coarse)) return value;
  const u = (value-start)*coarse;
  const knot = Math.round(u);
  return Math.abs(u-knot)*fine/coarse <= .5 ? start+knot/coarse : value;
}

function stitch(tile, adjacent) {
  const {bounds:b, geometry, heights, grid} = tile;
  const {position,uv,color,edge} = geometry.attributes;
  const n = b.samples-1, dx = n/(b.c1-b.c0), dy = n/(b.r1-b.r0);
  const band = Math.max(1,Math.ceil(dx*.12));
  function post(x,y) {
    const i = y*b.samples+x;
    let c = b.c0+x/dx, r = b.r0+y/dy;
    let h = .14+grid[i]*HEIGHT_SCALE;
    let weight = 0, gap = band, neighbour;
    for (const {other,x0,x1,y0,y1} of adjacent) {
      const u = Math.max(x0-c,0,c-x1)*dx, v = Math.max(y0-r,0,r-y1)*dy;
      if (u*u+v*v >= gap*gap) continue;
      gap = Math.sqrt(u*u+v*v);
      neighbour = other;
      if (!gap) break;
    }
    if (neighbour) {
      const a = neighbour.bounds;
      if (!gap) {
        const sx = ((a.samples ?? neighbour.cols)-1)/(a.c1-a.c0);
        const sy = ((a.samples ?? neighbour.rows)-1)/(a.r1-a.r0);
        c = align(c,a.c0,sx,dx);
        r = align(r,a.r0,sy,dy);
      }
      const t = 1-gap/band, w = t*t*(3-2*t);
      h += w*(neighbour.sample(c,r)-h);
      if (!a.level) weight = w;
    }
    heights[i] = h;
    position.setXYZ(i,(c/across-.5)*WORLD_W,(.5-r/down)*WORLD_D,h);
    uv.setXY(i,c/across,1-r/down);
    edge.setX(i,weight);
    sampleHypsometricRGB((h-.14)/HEIGHT_SCALE,true,tint);
    tint.toArray(color.array,3*i);
  }
  for (let y=0;y<=n;y++) {
    if (y<band || y>n-band) {
      for (let x=0;x<=n;x++) post(x,y);
    } else {
      for (let x=0;x<band;x++) { post(x,y); post(n-x,y); }
    }
  }
  for (const attr of [position,uv,color,edge]) attr.needsUpdate = true;
  geometry.computeVertexNormals();
  geometry.boundingSphere = null;
}

export function assemble(active, base, showBase) {
  const owners = new Array(stride*Math.ceil(down/4));
  const ordered = [...active.values()].sort((a,b)=>a.bounds.level-b.bounds.level);
  const holes = new Map();
  for (const tile of ordered) {
    const b = tile.bounds;
    const parent = tileAt(owners,b.c0,b.r0) ?? base;
    if (!holes.has(parent)) holes.set(parent,[]);
    holes.get(parent).push(b);
    for (let r=b.r0;r<b.r1;r+=4) for (let c=b.c0;c<b.c1;c+=4) {
      owners[Math.floor(r/4)*stride + Math.floor(c/4)] = tile;
    }
  }
  if (base.geometry) {
    base.bounds = world;
    base.sample = (c,r)=>sampleFloatGrid(base.heights,base.cols,base.rows,c,r);
    cut(base,showBase ? holes.get(base) ?? [] : []);
  }
  base.mesh.visible = showBase;
  // Process coarse neighbours first. Their adjusted corner heights are then
  // shared by both fine edges at a junction of three different levels.
  for (const tile of ordered) {
    cut(tile,holes.get(tile) ?? []);
    const edges = neighbours(tile,owners,showBase && base.geometry ? base : null);
    const key = edges.map(({other,x0,y0,x1,y1})=>
      `${other.bounds.id ?? 'base'}:${other.edgeRevision ?? 0}:${x0}:${y0}:${x1}:${y1}`).join(',');
    if (key === (tile.edgeKey ?? '')) continue;
    stitch(tile,edges);
    tile.edgeKey = key;
    tile.edgeRevision = (tile.edgeRevision ?? 0)+1;
  }
  return owners;
}
