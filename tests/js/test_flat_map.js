const assert = require('node:assert/strict');
const { test } = require('node:test');
const surface = import('../../web/static/collaborative-flat-surface.mjs');
const flat = import('../../web/static/collaborative-map-flat.mjs');

test('scale bar follows horizontal ground distance, including after a northward pan', async () => {
  const { mapScale } = await surface;
  const width = 640;
  const overview = mapScale(width, 1, 223.5);
  const close = mapScale(width, 32, 223.5);
  const north = mapScale(width, 32, 20);
  // The extent spans 14.6 degrees of longitude at 35°N, roughly 1,331 km.
  const span = bar => bar.length / bar.pixels * width;
  assert.ok(Math.abs(span(overview) - 1331000) < 2000);
  assert.ok(Math.abs(span(overview) - span(close) * 32) < .01);
  assert.ok(span(north) < span(close));
  assert.ok(close.interval < overview.interval);
});

test('pinching keeps the point under the moving fingers and clamps at the survey edges', async () => {
  const { moveView } = await flat;
  const whole = { x: 319.5, y: 223.5, zoom: 1 };
  const close = moveView(whole, 4, .25, .75, .35, .6);
  assert.ok(Math.abs(close.x + (.35-.5)*639/4 - .25*639) < 1e-6);
  assert.ok(Math.abs(close.y + (.6-.5)*447/4 - .75*447) < 1e-6);
  const edge = moveView(close, 1, 0, 1, 1, 0);
  assert.equal(edge.x, 639/8);
  assert.equal(edge.y, 447-447/8);
  assert.deepEqual(moveView(edge, .01, .5, .5), whole);
});

test('contours clarify a readable slope but never form a dark mesh when compressed', async () => {
  const { paintSurface, bands } = await surface;
  const image = { width: 100, height: 2, data: new Uint8ClampedArray(800) };
  const colors = new Set(bands.map(([, hex]) => parseInt(hex.slice(1),16)));
  function linePixels(span) {
    const field = new Float32Array([0, span, 0, span]);
    paintSurface(image, { field, stride: 2, cols: 1, rows: 1, offset: 0 }, 100, 1);
    let count = 0;
    for (let x=0; x<400; x+=4) {
      const [r,g,b] = image.data.subarray(x,x+3);
      if (!colors.has((r << 16) | (g << 8) | b)) count++;
    }
    return count;
  }
  assert.ok(linePixels(500) >= 4);
  assert.equal(linePixels(3000), 0);
});
