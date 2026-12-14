"""Sample the Collaborative map extent from Mapzen Terrarium tiles (USGS).
Run with uv run --with pillow python scripts/sample-collaborative-dem.py, then regenerate terrain.
"""
from concurrent.futures import ThreadPoolExecutor
from io import BytesIO
from math import asinh, pi, radians, tan
from pathlib import Path
from struct import pack
from urllib.request import urlopen

from PIL import Image


ZOOM = 7
SIZE = 256 << ZOOM
COLS, ROWS = 640, 448
WEST, EAST, SOUTH, NORTH = 102.2, 116.8, 30.8, 39.2


def tile(xy):
    x, y = xy
    url = f'https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{ZOOM}/{x}/{y}.png'
    with urlopen(url, timeout=30) as response:
        with Image.open(BytesIO(response.read())) as image:
            if image.size != (256, 256):
                raise ValueError(f'Unexpected tile size: {xy}')
            return image.convert('RGB')


def main():
    # Project each output sample independently: Mercator tile rows are not linear in latitude.
    xs = [((WEST + (EAST - WEST) * c / (COLS - 1)) / 360 + 0.5) * SIZE - 0.5 for c in range(COLS)]
    ys = [(1 - asinh(tan(radians(NORTH - (NORTH - SOUTH) * r / (ROWS - 1)))) / pi) * SIZE / 2 - 0.5
          for r in range(ROWS)]
    left, top = int(xs[0]) // 256, int(ys[0]) // 256
    nx = (int(xs[-1]) + 1) // 256 - left + 1
    ny = (int(ys[-1]) + 1) // 256 - top + 1
    mosaic = Image.new('RGB', (nx * 256, ny * 256))
    tiles = [(x, y) for x in range(left, left + nx) for y in range(top, top + ny)]
    with ThreadPoolExecutor(max_workers=4) as pool:
        for (x, y), image in zip(tiles, pool.map(tile, tiles)):
            mosaic.paste(image, ((x - left) * 256, (y - top) * 256))

    # Decode before interpolation, so byte carries never introduce artificial cliffs.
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
    if min(grid) < -100 or max(grid) > 9000:
        raise ValueError(f'Invalid elevations for the map extent: {min(grid)}–{max(grid)}')
    # The unsigned map format uses sea level as its lower bound.
    print(f'{min(grid)} m minimum; {sum(h < 0 for h in grid)} samples below sea level')
    grid = [max(0, h) for h in grid]
    target = Path(__file__).resolve().parents[1] / 'web/static/vendor/map-dem.bin'
    target.write_bytes(pack('<4H', COLS, ROWS, min(grid), max(grid)) + pack(f'<{len(grid)}H', *grid))
    print(f'{COLS} × {ROWS}, {min(grid)}–{max(grid)} m')


if __name__ == '__main__':
    main()
