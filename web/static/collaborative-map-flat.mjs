import { BBOX, STATION_GEO, across, down, cell, region, atCell, clamp, parseDemBinary } from './collaborative-grid.mjs?v=5';
import { elevationTile } from './collaborative-elevation-cache.mjs?v=2';
import { bands, mapScale, surface, paintSurface } from './collaborative-flat-surface.mjs?v=1';

const maxZoom = 64;

// Zoom about a pointer or the centre of a pinch. The viewport never extends
// beyond the course survey, even if a gesture starts on an edge.
export function moveView(view, factor, fromX, fromY, toX = fromX, toY = fromY) {
  const zoom = clamp(view.zoom * factor, 1, maxZoom);
  function axis(center, span, from, to) {
    const next = center + span * ((from - .5) / view.zoom - (to - .5) / zoom);
    const half = span / (2 * zoom);
    return clamp(next, half, span - half);
  }
  return { zoom, x: axis(view.x, across, fromX, toX), y: axis(view.y, down, fromY, toY) };
}

async function readGrid(url, signal) {
  const response = await fetch(url, { signal });
  if (!response.ok) throw Error('高程数据不可用');
  return parseDemBinary(await response.arrayBuffer());
}

// Only the DEMs already used by the sandbox are needed. Keep the overview
// underneath missing patches and retire requests as they leave the viewport.
function surveys(stations, index, redraw) {
  const loaded = new Map(), pending = new Map(), failed = new Set();
  const dx = .24 * across / (BBOX.lonMax - BBOX.lonMin);
  const dy = .20 * down / (BBOX.latMax - BBOX.latMin);
  const local = stations.map(({x, y, detailDem}) => ({
    id: detailDem, c0: x-dx, r0: y-dy, c1: x+dx, r1: y+dy,
  }));
  function visible({x, y, zoom}) {
    const wanted = new Map();
    if (zoom < 8) return wanted;
    const w = across / (2 * zoom), h = down / (2 * zoom);
    const right = Math.min(across, x+w), end = Math.min(down, y+h);
    if (!index) {
      for (const b of local) {
        if (b.c1 >= x-w && b.c0 <= x+w && b.r1 >= y-h && b.r0 <= y+h) wanted.set(b.id, b);
      }
      return wanted;
    }
    const detail = zoom >= 48 ? 3 : zoom >= 24 ? 2 : 1;
    for (let level = 1; level <= detail; level++) {
      let bottom;
      for (let r = Math.max(0, Math.floor(y-h)); r < end; r = bottom) {
        for (let c = Math.max(0, Math.floor(x-w)); c < right;) {
          const b = region(atCell(level, c, r));
          if (index.has(b.id)) wanted.set(b.id, b);
          bottom = b.r1;
          c = b.c1;
        }
      }
    }
    return wanted;
  }
  async function request(b) {
    const controller = new AbortController();
    pending.set(b.id, controller);
    try {
      const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(9000)]);
      const dem = b.level ? parseDemBinary(await elevationTile(`route-v1/${b.id}.bin`, b.samples, signal))
        : await readGrid(b.id, signal);
      if (!controller.signal.aborted) loaded.set(b.id, dem);
    } catch {
      if (!controller.signal.aborted) failed.add(b.id);
    } finally {
      if (pending.get(b.id) === controller) {
        pending.delete(b.id);
        redraw();
      }
    }
  }
  return view => {
    const wanted = view ? visible(view) : new Map();
    for (const [id, work] of pending) {
      if (!wanted.has(id)) { work.abort(); pending.delete(id); }
    }
    for (const id of loaded.keys()) if (!wanted.has(id)) loaded.delete(id);
    for (const id of failed) if (!wanted.has(id)) failed.delete(id);
    const patches = [];
    for (const [id, b] of wanted) {
      const dem = loaded.get(id);
      if (!dem) {
        if (pending.size < 4 && !pending.has(id) && !failed.has(id)) void request(b);
        continue;
      }
      const edge = (c,r) => !b.level || !loaded.has(atCell(b.level,c,r));
      const blend = { left: edge(b.c0-1,b.r0), right: edge(b.c1,b.r0), top: edge(b.c0,b.r0-1), bottom: edge(b.c0,b.r1) };
      patches.push({ ...b, dem, blend });
    }
    return { patches, ready: pending.size === 0 };
  };
}

function drawLabels(ctx, view, width, height, stations, active, grid, interval) {
  const boxes = [];
  const free = (x,y,w,h) => x-w>1 && x+w<width-1 && y-h>1 && y+h<height-1 &&
    boxes.every(p => Math.abs(p.x-x) > p.w+w || Math.abs(p.y-y) > p.h+h);
  function label(name,x,y,color) {
    ctx.strokeText(name,x,y);
    ctx.fillStyle = color;
    ctx.fillText(name,x,y);
  }
  ctx.lineJoin = 'round';
  ctx.textBaseline = 'middle';
  ctx.textAlign = 'center';
  ctx.strokeStyle = '#fffdf3';
  ctx.lineWidth = 3.5;
  const pins = [];
  for (const st of stations) {
    const x = width * (.5 + (st.x - view.x) * view.zoom / across);
    const y = height * (.5 + (st.y - view.y) * view.zoom / down);
    if (x < 0 || y < 0 || x > width || y > height) continue;
    const selected = st.no === active;
    const pin = { x, y, w: 5, h: 5, selected, name: st.name, no: st.no };
    boxes.push(pin);
    pins.push(pin);
  }
  // The selected station gets first choice of label position. Omit names that
  // would obscure another station on a phone; the station strip stays available.
  pins.sort((a,b) => Number(b.selected)-Number(a.selected));
  const size = width < 450 ? 13 : 15;
  ctx.font = `bold ${size}px sans-serif`;
  for (const pin of pins) {
    const { x, y, name, selected } = pin;
    const color = selected ? '#932821' : '#223b39';
    ctx.beginPath(); ctx.arc(x,y,selected ? 5 : 3.5,0,2*Math.PI);
    ctx.lineWidth = 2; ctx.stroke(); ctx.fillStyle = color; ctx.fill();
    const w = ctx.measureText(name).width/2 + 2, h = size/2 + 2;
    for (const [tx,ty] of [[x,y-h-7],[x,y+h+7],[x+w+7,y],[x-w-7,y]]) {
      if (!free(tx,ty,w,h)) continue;
      ctx.lineWidth = 3.5;
      label(name,tx,ty,color);
      boxes.push({ x:tx, y:ty, w, h, no:pin.no });
      break;
    }
  }
  // Prefer widely separated, nearly horizontal stretches of contour for numbers.
  const { field, stride, offset, cols, rows } = grid;
  ctx.font = '600 12px sans-serif';
  ctx.lineWidth = 3;
  for (let row=9; row<rows-9; row+=2) {
    for (let col=12; col<cols-12; col++) {
      const i = offset + row * stride + col, a = field[i], dy = field[i+stride] - a;
      const level = Math.round(a / interval) * interval;
      if (!level || Math.abs(dy)<1 || Math.abs(dy)>interval/9 || Math.abs(field[i+1]-a)>Math.abs(dy)) continue;
      const t = (level-a)/dy;
      if (t < 0 || t > 1) continue;
      const x = col * width / cols, y = (row+t) * height / rows;
      if (!free(x,y,22,13)) continue;
      label(String(level),x,y,'#583d25');
      boxes.push({x,y,w:84,h:59});
    }
  }
  return boxes.filter(p => p.no);
}

function gestures(canvas, move, pick) {
  const pointers = new Map();
  let start;
  function point(event) {
    const rect = canvas.getBoundingClientRect();
    return { x: event.clientX - rect.left, y: event.clientY - rect.top };
  }
  function center() {
    const [a,b] = pointers.values();
    if (!b) return { ...a, span: 1 };
    return { x:(a.x+b.x)/2, y:(a.y+b.y)/2, span:Math.max(1,Math.hypot(b.x-a.x,b.y-a.y)) };
  }
  canvas.addEventListener('pointerdown', e => {
    if (e.button !== 0) return;
    canvas.setPointerCapture(e.pointerId);
    const p = point(e);
    start = pointers.size ? null : p;
    pointers.set(e.pointerId, p);
  });
  canvas.addEventListener('pointermove', e => {
    if (!pointers.has(e.pointerId)) return;
    const prev = center(), p = point(e);
    pointers.set(e.pointerId, p);
    if (start && Math.hypot(p.x-start.x,p.y-start.y) > 5) start = null;
    const next = center();
    move(next.span/prev.span,prev.x/canvas.clientWidth,prev.y/canvas.clientHeight,
      next.x/canvas.clientWidth,next.y/canvas.clientHeight);
  });
  canvas.addEventListener('pointerup', e => {
    if (pointers.delete(e.pointerId) && start) pick(start);
    start = null;
  });
  canvas.addEventListener('lostpointercapture', e => { pointers.delete(e.pointerId); start = null; });
  canvas.addEventListener('wheel', e => {
    e.preventDefault();
    const p = point(e);
    const delta = e.deltaMode ? e.deltaY * 32 : e.deltaY;
    move(2 ** clamp(-delta/300, -1, 1),p.x/canvas.clientWidth,p.y/canvas.clientHeight);
  }, { passive: false });
  canvas.addEventListener('keydown', e => {
    const arrows = { ArrowLeft:[.65,.5], ArrowRight:[.35,.5], ArrowUp:[.5,.65], ArrowDown:[.5,.35] };
    if (e.key in arrows) move(1,.5,.5,...arrows[e.key]);
    else if (['+','=','-'].includes(e.key)) move(e.key === '-' ? .5 : 2,.5,.5);
    else return;
    e.preventDefault();
  });
}

export async function createElevationMap(el, stops, choose, signal) {
  const {demUrl, routeIndex} = document.getElementById('collaborative-map-stage').dataset;
  const [base, ids] = await Promise.all([
    readGrid(demUrl, signal),
    routeIndex && fetch(routeIndex, { signal: AbortSignal.any([signal, AbortSignal.timeout(3500)]) })
      .then(r => r.ok ? r.json() : null).catch(() => null),
  ]);
  signal.throwIfAborted();
  const stations = stops.map(st => {
    const {lon,lat} = STATION_GEO[st.no];
    const [x,y] = cell(lon,lat);
    return { ...st, x, y };
  });
  const canvas = el.querySelector('canvas'), ctx = canvas.getContext('2d', { alpha:false });
  const scale = el.querySelector('.route-map-scale'), note = el.querySelector('.route-contour-step');
  const [minus, plus] = el.querySelectorAll('[data-zoom]');
  const legend = el.querySelector('.route-elevation-scale');
  for (const [min,color] of bands) {
    const swatch = document.createElement('span'), tick = document.createElement('small');
    swatch.style.backgroundColor = color;
    tick.textContent = String(min);
    swatch.append(tick);
    legend.append(swatch);
  }
  let view = {x:across/2,y:down/2,zoom:1}, active, image, frame, targets = [];
  const tiles = surveys(stations, ids?.length ? new Set(ids) : null, redraw);
  function redraw() {
    if (frame) return;
    canvas.dataset.settled = 'false';
    frame = requestAnimationFrame(draw);
  }
  function draw() {
    frame = 0;
    const w = canvas.clientWidth, h = canvas.clientHeight;
    if (!w || !h) { tiles(null); return; }
    const ratio = Math.min(devicePixelRatio, 2);
    const width = Math.round(w * ratio), height = Math.round(h * ratio);
    if (!image || width !== image.width || height !== image.height) {
      canvas.width = width; canvas.height = height;
      image = ctx.createImageData(width,height);
      ctx.setTransform(width/w,0,0,height/h,0,0);
    }
    const {length,pixels,interval} = mapScale(w,view.zoom,view.y);
    const {patches,ready} = tiles(view);
    const grid = surface(base,patches,view,w,h);
    paintSurface(image,grid,interval,ratio);
    ctx.putImageData(image,0,0);
    targets = drawLabels(ctx,view,w,h,stations,active,grid,interval);
    scale.textContent = length < 1000 ? `${length} 米` : `${length/1000} 千米`;
    scale.style.width = `${pixels}px`;
    note.textContent = `等高距 ${interval} 米`;
    minus.disabled = view.zoom === 1;
    plus.disabled = view.zoom === maxZoom;
    canvas.dataset.settled = String(ready);
  }
  function move(...args) {
    const next = moveView(view,...args);
    if (next.x === view.x && next.y === view.y && next.zoom === view.zoom) return;
    view = next;
    redraw();
  }
  for (const button of [minus,plus]) button.onclick = () => move(Number(button.dataset.zoom),.5,.5);
  gestures(canvas,move,({x,y}) => {
    const hit = targets.find(p => Math.abs(p.x-x) <= p.w+4 && Math.abs(p.y-y) <= p.h+4);
    if (hit) choose(hit.no);
  });
  new ResizeObserver(redraw).observe(canvas);
  return {
    select(no) {
      if (active !== undefined || no !== stations[0].no) {
        const {x,y} = stations.find(s => s.no === no);
        view = moveView({x,y,zoom:Math.max(4,view.zoom)},1,.5,.5);
      }
      active = no;
      redraw();
    },
  };
}
