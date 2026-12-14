"""Generate north-up station DEMs from Mapzen Terrarium tiles on AWS.
Run: uv run --with pillow python scripts/sample-collaborative-detail.py
Source: https://s3.amazonaws.com/elevation-tiles-prod/terrarium/10/{x}/{y}.png
"""
from concurrent.futures import ThreadPoolExecutor
from functools import lru_cache
from importlib import import_module
from math import asinh, pi, radians, tan
from pathlib import Path
import re
from struct import pack

from PIL import Image


STATIC = Path(__file__).resolve().parents[1] / 'web/static'
COLS, ROWS = 221, 201
# Reuse the overview downloader, not its coarse raster. At these latitudes
# zoom 10 supplies ~122–130 m pixels for a ~193–222 m output grid.
dem = import_module('sample-collaborative-dem')
dem.ZOOM = 10
SIZE = 256 << dem.ZOOM
tile = lru_cache(maxsize=24)(dem.tile)


def stations():
    source = (STATIC / 'collaborative-map-three.mjs').read_text(encoding='utf-8')
    block = source.split('const STATION_GEO = {', 1)[1].split('};', 1)[0]
    matches = re.findall(r'(\d+):\s*\{\s*lon:\s*([\d.]+),\s*lat:\s*([\d.]+)', block)
    if sorted(int(no) for no, _, _ in matches) != list(range(1, 11)):
        raise ValueError('Expected STATION_GEO coordinates for stations 1–10')
    return [(int(no), float(lon), float(lat)) for no, lon, lat in matches]


def sample(lon, lat, pool):
    # Match sample-collaborative-dem.py: pixel centres, inclusive bounds, nonlinear Mercator y.
    xs = [((lon - 0.24 + 0.48 * c / (COLS - 1)) / 360 + 0.5) * SIZE - 0.5 for c in range(COLS)]
    ys = [(1 - asinh(tan(radians(lat + 0.20 - 0.40 * r / (ROWS - 1)))) / pi) * SIZE / 2 - 0.5
          for r in range(ROWS)]
    left, top = int(xs[0]) // 256, int(ys[0]) // 256
    nx = (int(xs[-1]) + 1) // 256 - left + 1
    ny = (int(ys[-1]) + 1) // 256 - top + 1
    mosaic = Image.new('RGB', (nx * 256, ny * 256))
    tiles = [(x, y) for x in range(left, left + nx) for y in range(top, top + ny)]
    for (x, y), image in zip(tiles, pool.map(tile, tiles)):
        mosaic.paste(image, ((x - left) * 256, (y - top) * 256))

    pixels = mosaic.load()

    def elevation(x, y):
        red, green, blue = pixels[x, y]
        return 256 * red + green + blue / 256 - 32768

    grid = []
    for y in ys:
        j, dy = int(y) - top * 256, y - int(y)
        for x in xs:
            i, dx = int(x) - left * 256, x - int(x)
            a = elevation(i, j) * (1 - dx) + elevation(i + 1, j) * dx
            b = elevation(i, j + 1) * (1 - dx) + elevation(i + 1, j + 1) * dx
            grid.append(round(a * (1 - dy) + b * dy))
    return grid


def main():
    target = STATIC / 'vendor/detail'
    target.mkdir(parents=True, exist_ok=True)
    with ThreadPoolExecutor(max_workers=4) as pool:
        for no, lon, lat in stations():
            grid = sample(lon, lat, pool)
            low, high = min(grid), max(grid)
            if not 0 <= low < high <= 9000:
                raise ValueError(f'Station {no}: invalid elevation range {low}–{high} m')
            data = pack(f'<4H{len(grid)}H', COLS, ROWS, low, high, *grid)
            (target / f'{no}.bin').write_bytes(data)
            print(f'{no}.bin: {COLS} × {ROWS}, {low}–{high} m', flush=True)


if __name__ == '__main__':
    main()
