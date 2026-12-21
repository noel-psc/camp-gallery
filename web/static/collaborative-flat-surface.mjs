import { across, down, BBOX, clamp, sampleFloatGrid } from './collaborative-grid.mjs?v=5';

// Lower limits in metres. A given colour always means the same height.
export const bands = [
  [0, '#62a77f'], [200, '#8dc375'], [500, '#c6d990'], [1000, '#f5e5a1'],
  [1500, '#efc477'], [2000, '#df9957'], [2500, '#b96b40'], [3000, '#84462f'],
];
const rgb = bands.map(([, hex]) => hex.slice(1).match(/../g).map(pair => parseInt(pair, 16)));

// The overview is north-up and evenly spaced in lon/lat. Horizontal distances
// depend on the current centre latitude, not on the screen's device pixel ratio.
export function mapScale(width, zoom, row) {
  const latitude = BBOX.latMax - row / down * (BBOX.latMax - BBOX.latMin);
  const metres = 111320 * Math.cos(latitude * Math.PI / 180) * (BBOX.lonMax - BBOX.lonMin) / (width * zoom);
  const limit = metres * Math.min(116, width * .28);
  const unit = 10 ** Math.floor(Math.log10(limit));
  const length = [5, 3, 2, 1].find(n => n * unit <= limit) * unit;
  const interval = metres >= 1250 ? 1000 : metres >= 400 ? 500 : metres >= 120 ? 250 : 100;
  return { interval, length, pixels: length / metres };
}

// Generalise in screen space, leaving every DEM untouched. Including a margin
// keeps the contours continuous when a ridge crosses the edge of the window.
function smooth(field, stride, count, step) {
  for (let line = 0; line < count; line++) {
    let i = step === 1 ? line * stride : line;
    let before = field[i], current = before;
    for (let j = 1; j < stride; j++, i += step) {
      const after = field[i + step];
      field[i] = (before + 2 * current + after) / 4;
      before = current;
      current = after;
    }
  }
}

export function surface(base, patches, view, width, height) {
  const cols = Math.ceil(width / 2), rows = Math.ceil(height / 2);
  const margin = 4, stride = cols + 1 + 2 * margin, lines = rows + 1 + 2 * margin;
  const field = new Float32Array(stride * lines);
  const dx = across / (cols * view.zoom), dy = down / (rows * view.zoom);
  const left = view.x - dx * (cols / 2 + margin), top = view.y - dy * (rows / 2 + margin);
  function sample({ grid, cols, rows }, c0, r0, c1, r1, blend) {
    const x0 = blend ? Math.max(0, Math.ceil((c0 - left) / dx)) : 0;
    const y0 = blend ? Math.max(0, Math.ceil((r0 - top) / dy)) : 0;
    const x1 = blend ? Math.min(stride - 1, Math.floor((c1 - left) / dx)) : stride - 1;
    const y1 = blend ? Math.min(lines - 1, Math.floor((r1 - top) / dy)) : lines - 1;
    for (let y = y0; y <= y1; y++) {
      const r = (top + y * dy - r0) / (r1 - r0);
      for (let x = x0; x <= x1; x++) {
        const c = (left + x * dx - c0) / (c1 - c0);
        const height = sampleFloatGrid(grid, cols, rows, c * (cols - 1), r * (rows - 1));
        const i = y * stride + x;
        // Feather only exposed survey edges. Neighbouring tiles share border posts.
        const weight = blend ? Math.min(1, 12 * Math.min(blend.left ? c : 1, blend.right ? 1-c : 1,
          blend.top ? r : 1, blend.bottom ? 1-r : 1)) : 1;
        field[i] += (height - field[i]) * weight;
      }
    }
  }
  sample(base, 0, 0, across, down);
  for (const p of patches) sample(p.dem, p.c0, p.r0, p.c1, p.r1, p.blend);
  for (let pass = 0; pass < margin; pass++) {
    smooth(field, stride, lines, 1);
    smooth(field, lines, stride, stride);
  }
  return { field, stride, cols, rows, offset: margin * (stride + 1) };
}

// Interpolate height before applying the colour key. Antialias the lines in
// CSS pixels; crowding is measured perpendicular to the local slope.
export function paintSurface(image, grid, interval, ratio) {
  const { data, width, height } = image;
  const { field, stride, cols, rows, offset } = grid;
  const stepX = cols / width, stepY = rows / height;
  let i = 0;
  for (let y = 0; y < height; y++) {
    const v = (y + .5) * stepY, row = Math.floor(v), fy = v - row;
    let previous = -1, a, b, slope, fade;
    for (let x = 0; x < width; x++) {
      const u = (x + .5) * stepX, col = Math.floor(u);
      if (previous !== col) {
        const j = offset + row * stride + col;
        const left = field[j], right = field[j+1];
        const dy = field[j+stride] - left, dy2 = field[j+stride+1] - right;
        a = left + fy * dy;
        b = right + fy * dy2 - a;
        slope = Math.sqrt((b * stepX) ** 2 + ((dy + dy2) * .5 * stepY) ** 2);
        const spacing = interval / (slope * ratio);
        fade = clamp((spacing - 6) / 6, 0, 1);
        previous = col;
      }
      const h = a + b * (u - col);
      let band = 0;
      while (band + 1 < bands.length && h >= bands[band + 1][0]) band++;
      const color = rgb[band];
      const level = Math.round(h / interval) * interval;
      const distance = Math.abs(h - level);
      const stroke = level && slope > .02 && distance < slope * (ratio + 1)
        ? fade * clamp(.5 + .57 * ratio - distance / slope, 0, 1) * .72 : 0;
      data[i++] = color[0] + stroke * (76 - color[0]);
      data[i++] = color[1] + stroke * (49 - color[1]);
      data[i++] = color[2] + stroke * (28 - color[2]);
      data[i++] = 255;
    }
  }
}
