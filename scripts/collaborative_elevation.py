"""Build north-up route-v1 height tiles from AWS Open Data Copernicus DEM.

python3 scripts/collaborative_elevation.py  # requires numpy, requests and Pillow with libtiff
Source layout: https://copernicus-dem-30m.s3.amazonaws.com/readme.html
Public attribution for the resampled grids:
produced using Copernicus WorldDEM-30 © DLR e.V. 2010-2014 and © Airbus Defence and Space GmbH 2014-2018 provided under COPERNICUS by the European Union and ESA; all rights reserved.
produced using Copernicus WorldDEM-90 © DLR e.V. 2010-2014 and © Airbus Defence and Space GmbH 2014-2018 provided under COPERNICUS by the European Union and ESA; all rights reserved
"""

import argparse
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from functools import lru_cache
import hashlib
import json
from pathlib import Path
import struct
from tempfile import NamedTemporaryFile
import time

import numpy as np
from PIL import Image
import requests


ROOT = Path.home() / '.cache/camp-gallery/route-v1'
CACHE = ROOT / 'dem'
OUTPUT = ROOT / 'tiles/route-v1'
# Samples per degree. At 30–40°N, both axes have the same angular spacing.
RATE = {90: 1200, 30: 3600}


def cells(tile):
    w, s, e, n = tile['bbox']
    if not (102.2 <= w < e <= 116.8 and 30.8 <= s < n <= 39.2):
        raise ValueError(f'Out of bounds: {tile}')
    metres = 90 if tile['level'] == 1 else 30
    rate = RATE[metres]
    # AWS removed the east and south posts; include neighbours for interpolation.
    for y in range(int((40 - n) * rate) // rate, (int((40 - s) * rate) + 1) // rate + 1):
        for x in range(int((w - 102) * rate) // rate, (int((e - 102) * rate) + 1) // rate + 1):
            yield metres, 39 - y, 102 + x


def source(cell):
    metres, lat, lon = cell
    name = f'Copernicus_DSM_COG_{metres // 3}_N{lat:02}_00_E{lon:03}_00_DEM'
    return CACHE / f'{name}.tif'


def fetch(cell):
    dest = source(cell)
    if dest.is_file():
        return 0
    metres = cell[0]
    url = f'https://copernicus-dem-{metres}m.s3.amazonaws.com/{dest.stem}/{dest.name}'
    for attempt in range(4):
        tmp = None
        try:
            with requests.get(url, stream=True, timeout=(10, 45)) as response:
                response.raise_for_status()
                size = int(response.headers['Content-Length'])
                if not 0 < size <= RATE[metres] ** 2 * 6:
                    raise ValueError(f'Unexpected DEM size {size}: {url}')
                digest = hashlib.md5(usedforsecurity=False)
                with NamedTemporaryFile(dir=CACHE, prefix=dest.name, suffix='.part', delete=False) as out:
                    tmp = Path(out.name)
                    for chunk in response.iter_content(256 * 1024):
                        out.write(chunk)
                        digest.update(chunk)
                etag = response.headers.get('ETag', '').strip('"')
                if tmp.stat().st_size != size or (len(etag) == 32 and digest.hexdigest() != etag):
                    raise OSError(f'Corrupt transfer: {url}')
            tmp.replace(dest)
            return size
        except (requests.ConnectionError, requests.Timeout, requests.exceptions.ChunkedEncodingError,
                requests.HTTPError) as exc:
            if attempt == 3 or (exc.response is not None and exc.response.status_code == 404):
                raise
            time.sleep(2 ** attempt)
        finally:
            if tmp is not None:
                tmp.unlink(missing_ok=True)


@lru_cache(maxsize=12)
def raster(cell):
    metres, lat, lon = cell
    rate = RATE[metres]
    with Image.open(source(cell)) as image:
        scale = image.tag_v2.get(33550, ())
        tie = image.tag_v2.get(33922, ())
        if (image.size != (rate, rate) or image.mode != 'F'
                or tie != (0, 0, 0, lon, lat + 1, 0)
                or len(scale) < 2 or not np.allclose(scale[:2], 1 / rate)):
            raise ValueError(f'Unexpected DEM grid: {cell}')
        try:
            data = np.asarray(image)
        except OSError as exc:
            raise ValueError(f'Unreadable DEM: {source(cell)}') from exc
        return data


def sample(tile, keys):
    """Interpolate across degree seams from the same absolute pixel coordinates."""
    w, s, e, n = tile['bbox']
    count = tile['samples']
    rate = RATE[keys[0][0]]
    xs = (np.linspace(w, e, count) - 102) * rate
    ys = (40 - np.linspace(n, s, count)) * rate
    left, right = int(xs[0]), int(xs[-1]) + 2
    top, bottom = int(ys[0]), int(ys[-1]) + 2
    # Copy just the local window plus its one-post interpolation halo.
    window = np.empty((bottom - top, right - left), dtype=np.float32)
    for key in keys:
        _, lat, lon = key
        x, y = (lon - 102) * rate, (39 - lat) * rate
        x0, x1 = max(x, left), min(x + rate, right)
        y0, y1 = max(y, top), min(y + rate, bottom)
        window[y0-top:y1-top, x0-left:x1-left] = raster(key)[y0-y:y1-y, x0-x:x1-x]
    if not (-100 <= window.min() <= window.max() <= 9000):
        raise ValueError(f'Missing or invalid elevations in {keys}')

    i, j = xs.astype(int), ys.astype(int)
    dx, dy = xs - i, (ys - j)[:, None]
    i, j = i - left, (j - top)[:, None]
    north = window[j, i] * (1 - dx) + window[j, i + 1] * dx
    south = window[j + 1, i] * (1 - dx) + window[j + 1, i + 1] * dx
    # The wire format has no signed heights. Clamp at sea level after interpolation.
    return np.maximum(0, np.rint(north * (1 - dy) + south * dy)).astype('<u2')


def output(tile):
    ident = f"{tile['level']}/{tile['x']}/{tile['y']}"
    if tile['id'] != ident:
        raise ValueError(f'Unexpected tile ID: {tile}')
    return OUTPUT / f'{ident}.bin'


def existing(path, count):
    if not path.is_file() or path.stat().st_size != 8 + 2 * count ** 2:
        return None
    data = path.read_bytes()
    grid = np.frombuffer(data, dtype='<u2', offset=8).reshape(count, count)
    if struct.unpack_from('<4H', data) == (count, count, grid.min(), grid.max()):
        return grid
    return None


def save(path, grid):
    rows, cols = grid.shape
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = None
    try:
        with NamedTemporaryFile(dir=path.parent, prefix=path.name, suffix='.part', delete=False) as out:
            tmp = Path(out.name)
            out.write(struct.pack('<4H', cols, rows, grid.min(), grid.max()))
            out.write(grid)
        tmp.chmod(0o644)
        tmp.replace(path)
    finally:
        if tmp is not None:
            tmp.unlink(missing_ok=True)


def match_edges(tile, grid, pending):
    """Keep only unpaired edges; works in any plan order, including resumed runs."""
    level, x, y = tile['level'], tile['x'], tile['y']
    matched = 0
    for axis, col, row, values in (
            ('x', x, y, grid[:, 0]), ('x', x + 1, y, grid[:, -1]),
            ('y', x, y, grid[0]), ('y', x, y + 1, grid[-1])):
        key = level, axis, col, row
        previous = pending.pop(key, None)
        if previous is None:
            pending[key] = values.copy()
        elif not np.array_equal(values, previous):
            raise ValueError(f'Inconsistent shared edge: {key}')
        else:
            matched += 1
    return matched


def build(tiles, jobs, refresh):
    CACHE.mkdir(parents=True, exist_ok=True)
    required = dict.fromkeys(key for tile in tiles for key in cells(tile))
    # Bound the combined footprint even before receiving any Content-Lengths.
    limit = sum(RATE[k[0]] ** 2 * 6 for k in required)
    limit += sum(8 + 2 * t['samples'] ** 2 for t in tiles)
    if limit > 9_000_000_000:
        raise ValueError('Plan exceeds DEM disk budget')
    print(f'Plan: {len(tiles)} tiles; source cells by metres: {dict(Counter(k[0] for k in required))}')
    pending = {}
    counts, sizes, seams = Counter(), Counter(), Counter()
    missing, failed = [], {}
    lows, highs = {}, {}
    written = 0
    with ThreadPoolExecutor(jobs) as pool:
        downloads = {}
        for tile in tiles:
            path = output(tile)
            if refresh or not path.is_file() or path.stat().st_size != 8 + 2 * tile['samples'] ** 2:
                for key in cells(tile):
                    if key not in downloads:
                        downloads[key] = pool.submit(fetch, key)
        for index, tile in enumerate(tiles, 1):
            path = output(tile)
            level = tile['level']
            grid = None if refresh else existing(path, tile['samples'])
            if grid is None:
                keys = list(cells(tile))
                for key in keys:
                    if key not in downloads:
                        downloads[key] = pool.submit(fetch, key)
                    try:
                        downloads[key].result()
                    except (OSError, ValueError) as exc:
                        if key not in failed:
                            print(f'Failed source {key}: {exc}', flush=True)
                            failed[key] = exc
                if any(key in failed for key in keys):
                    missing.append(tile['id'])
                    continue
                try:
                    grid = sample(tile, keys)
                except (OSError, ValueError) as exc:
                    print(f"Cannot sample {tile['id']}: {exc}", flush=True)
                    missing.append(tile['id'])
                    continue
                save(path, grid)
                written += 1
            counts[level] += 1
            sizes[level] += grid.nbytes + 8
            seams[level] += match_edges(tile, grid, pending)
            lows[level] = min(lows.get(level, 65535), int(grid.min()))
            highs[level] = max(highs.get(level, 0), int(grid.max()))
            if index % 100 == 0:
                print(f'{index}/{len(tiles)}, written {written}, missing {len(missing)}', flush=True)
    print(f'Written {written}; downloaded {sum(f.result() for k, f in downloads.items() if k not in failed)} bytes')
    for level in sorted(counts):
        print(f'L{level}: {counts[level]} tiles, {sizes[level]} bytes, '
              f'{lows[level]}–{highs[level]} m, {seams[level]} shared edges')
    for metres in RATE:
        files = [source(k) for k in required if k[0] == metres and source(k).is_file()]
        print(f'GLO-{metres}: {len(files)} files, {sum(p.stat().st_size for p in files)} bytes')
    if missing:
        raise SystemExit(f'Missing {len(missing)}: {", ".join(missing)}')


def main():
    parser = argparse.ArgumentParser(description='Generate route-v1 Copernicus elevation grids')
    parser.add_argument('--jobs', type=int, default=4, choices=range(1, 9))
    parser.add_argument('--refresh', action='store_true', help='Rebuild grids from cached DEM')
    args = parser.parse_args()
    tiles = json.loads((ROOT / 'plan.json').read_bytes())['tiles']
    build(tiles, args.jobs, args.refresh)


if __name__ == '__main__':
    main()
