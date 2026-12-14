"""North-up Sentinel-2 L2A textures for route-v1.

uv run --python 3.13 --with rasterio --with pillow --with requests python -B scripts/collaborative_imagery.py

Contains modified Copernicus Sentinel data 2024. Source and legal notice:
https://registry.opendata.aws/sentinel-2-l2a-cogs/
https://sentinels.copernicus.eu/documents/247904/690755/Sentinel_Data_Legal_Notice
https://earth-search.aws.element84.com/v1/collections/sentinel-2-l2a/items/{id}
"""
import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
from contextlib import ExitStack
from importlib import import_module
from io import BytesIO
import json
from math import ceil, floor
from pathlib import Path
from threading import local
from time import sleep

import numpy as np
from PIL import Image
import rasterio
from rasterio.enums import Resampling
from rasterio.transform import from_bounds
from rasterio.warp import reproject, transform_bounds
from rasterio.windows import Window
import requests

sample = import_module('sample-collaborative-imagery')
# Earth Search, 2024: fill gaps between the pinned station passes. Use the
# same overpass in adjoining MGRS squares where possible. Even tiny slivers
# on the southern and eastern margins of L2 must be covered.
EXTRA = [
    ('S2B', '20241022', ['48SWD', '48SYF']),
    ('S2A', '20240514', ['49SET', '49SES']),
    ('S2B', '20241128', ['49SBT', '49SCT', '48SYC', '49SCS']),
    ('S2B', '20241023', ['49SGR', '50SKB']),
    ('S2A', '20241024', ['49SBV', '49SDA']),
    ('S2B', '20241030', ['50SLA']),
    # Only replace cloudy/shadowed pixels left by the passes above.
    ('S2A', '20240517', ['49SBT']),
    ('S2A', '20241014', ['49SCT', '49SBT']),
    ('S2B', '20241002', ['48SYC']),
    ('S2B', '20241029', ['49SDB']),
    ('S2A', '20240514', ['49SFT']),
    ('S2A', '20241028', ['49SFT', '49SGS']),
    ('S2A', '20241024', ['48SYE']),
    ('S2B', '20241023', ['50SKA']),
]
SCENES = list(dict.fromkeys(f'{sat}_{tile}_{date}_0_L2A'
                           for sat, date, tiles in [*sample.SCENES.values(), *EXTRA]
                           for tile in tiles))
HEADER = 32768
CLOUD = [3, 8, 9, 10]
http = local()


def fetch(scene, asset, start=0, size=None):
    _, tile, date, *_ = scene.split('_')
    url = (f'{sample.ROOT}/{tile[:2]}/{tile[2]}/{tile[3:]}/{date[:4]}/'
           f'{int(date[4:6])}/{scene}/{asset}.tif')
    headers = {} if size is None else {'Range': f'bytes={start}-{start + size - 1}'}
    if not hasattr(http, 'session'):
        http.session = requests.Session()
    for attempt in range(5):
        try:
            response = http.session.get(url, headers=headers, timeout=(10, 60))
            response.raise_for_status()
            if size is not None and (response.status_code != 206 or len(response.content) != size
                                     or not response.headers['Content-Range'].startswith(
                                         f'bytes {start}-{start + size - 1}/')):
                raise ValueError(f'Invalid range response: {url} {headers}')
            return response.content
        except requests.RequestException as error:
            if attempt == 4 or (error.response is not None and error.response.status_code == 404):
                raise
            sleep(2 ** attempt)


def atomic(path, data):
    tmp = path.with_suffix(path.suffix + '.tmp')
    tmp.write_bytes(data)
    tmp.replace(path)


def prepare(cache, scene):
    scl = cache / f'{scene}_SCL.tif'
    if not scl.exists():
        atomic(scl, fetch(scene, 'SCL'))
    # Native TIFF tile ranges only. This sparse private cache is NOT a full
    # TCI; do not let GDAL read an overview or a block outside the window.
    path = cache / f'{scene}.sparse'
    if not path.exists():
        atomic(path, fetch(scene, 'TCI', 0, HEADER))


def window(src, bbox):
    bounds = transform_bounds('EPSG:4326', src.crs, *bbox, densify_pts=3)
    win = src.window(*bounds)
    # Pad for the cubic kernel even at the L2 reduction ratio.
    left = max(0, floor(win.col_off) - 10)
    top = max(0, floor(win.row_off) - 10)
    right = min(src.width, ceil(win.col_off + win.width) + 10)
    bottom = min(src.height, ceil(win.row_off + win.height) + 10)
    if right > left and bottom > top:
        return Window(left, top, right - left, bottom - top)


def warp(src, win, tile, method):
    side = tile['pixels']
    out = np.zeros((src.count, side, side), dtype=np.uint8)
    # Read 1:1 so both levels actually use the original 10 m TCI grid.
    reproject(src.read(window=win), out, src_transform=src.window_transform(win),
              src_crs=src.crs, dst_crs='EPSG:4326', src_nodata=0, dst_nodata=0,
              dst_transform=from_bounds(*tile['bbox'], side, side), resampling=method)
    return out


def mosaic(scls, tile):
    side = tile['pixels']
    classes = np.zeros((side, side), dtype=np.uint8)
    owner = np.zeros_like(classes)
    replace = np.ones_like(classes, dtype=bool)
    for index, (src, extent) in enumerate(scls, 1):
        w, s, e, n = extent
        x0, y0, x1, y1 = tile['bbox']
        if x1 <= w or x0 >= e or y1 <= s or y0 >= n:
            continue
        win = window(src, tile['bbox'])
        if win is None:
            continue
        scl = warp(src, win, tile, Resampling.nearest)[0]
        valid = (scl > 1) & replace
        if not valid.any():
            continue
        clear = valid & ~np.isin(scl, CLOUD)
        take = clear | (valid & (classes == 0))
        owner[take] = index
        np.copyto(classes, scl, where=take)
        replace[clear] = False
        if not replace.any():
            break
    missing = int(np.count_nonzero(classes == 0))
    if missing:
        raise ValueError(f"{tile['id']}: {missing} missing SCL pixels")
    return owner, classes


def blocks(src, win):
    h, w = src.block_shapes[0]
    for y in range(win.row_off // h, ceil((win.row_off + win.height) / h)):
        for x in range(win.col_off // w, ceil((win.col_off + win.width) / w)):
            offset = int(src.get_tag_item(f'BLOCK_OFFSET_{x}_{y}', 'TIFF', bidx=1))
            size = int(src.get_tag_item(f'BLOCK_SIZE_{x}_{y}', 'TIFF', bidx=1))
            yield offset, size


def download(cache, key):
    scene, offset, size = key
    data = fetch(scene, 'TCI', offset, size)
    with (cache / f'{scene}.sparse').open('r+b') as f:
        f.seek(offset)
        f.write(data)


def inputs(cache, stack):
    scls, images = [], []
    for scene in SCENES:
        src = stack.enter_context(rasterio.open(cache / f'{scene}_SCL.tif'))
        scls.append((src, transform_bounds(src.crs, 'EPSG:4326', *src.bounds)))
        tci = stack.enter_context(rasterio.open(cache / f'{scene}.sparse'))
        if tci.res != (10, 10) or tci.count != 3 or tci.profile['interleave'] != 'pixel':
            raise ValueError(f'{scene}: unexpected TCI grid')
        images.append(tci)
    return scls, images


def sources(owner, images, tile):
    for index, count in enumerate(np.bincount(owner.ravel())):
        if count:
            src = images[index - 1]
            yield index, SCENES[index - 1], src, window(src, tile['bbox']), int(count)


def prefetch(cache, tiles, workers):
    ledger = cache / 'blocks.jsonl'
    have = set()
    if ledger.exists():
        for line in ledger.read_text().splitlines():
            scene, start, size = json.loads(line)
            if (cache / f'{scene}.sparse').stat().st_size >= start + size:
                have.add((scene, start, size))
    with ExitStack() as stack, ThreadPoolExecutor(workers) as pool, ledger.open('a') as log:
        scls, images = inputs(cache, stack)
        jobs = {}
        for tile in tiles:
            try:
                owner, _ = mosaic(scls, tile)
            except ValueError as exc:
                print(exc, flush=True)
                continue  # render records the tile-level failure
            for _, scene, src, win, _ in sources(owner, images, tile):
                for offset, size in blocks(src, win):
                    key = scene, offset, size
                    if key not in have:
                        jobs[pool.submit(download, cache, key)] = key
                        have.add(key)
        print(f'{len(tiles)} tiles: {len(jobs)} new blocks, '
              f'{sum(key[2] for key in jobs.values()):,} bytes', flush=True)
        for n, job in enumerate(as_completed(jobs), 1):
            key = jobs[job]
            try:
                job.result()
            except (requests.RequestException, ValueError) as exc:
                print(f'{key}: {exc}', flush=True)
                have.remove(key)
                continue
            print(json.dumps(key), file=log, flush=True)
            if n % 50 == 0:
                print(f'{n}/{len(jobs)} blocks', flush=True)
    return have


def render(tile, output, have, scls, images):
    owner, classes = mosaic(scls, tile)
    rgb = np.empty((3, *owner.shape), dtype=np.uint8)
    counts = {}
    for index, scene, src, win, count in sources(owner, images, tile):
        if any((scene, start, size) not in have for start, size in blocks(src, win)):
            raise ValueError(f'{scene}: missing native block')
        image = warp(src, win, tile, Resampling.cubic)
        take = owner == index
        np.copyto(rgb, image, where=take)
        counts[scene] = count
    # SCL at 20 m can be valid over isolated zero TCI samples in deep
    # terrain shade. Interpolate only immediate valid neighbours, never
    # propagate over larger holes. Track these pixels separately.
    valid = rgb.any(axis=0)
    missing = int(valid.size - np.count_nonzero(valid))
    if missing:
        rows, cols = np.where(~valid)
        sums = np.zeros((3, missing), dtype=np.uint16)
        count = np.zeros(missing, dtype=np.uint8)
        for dy in (-1, 0, 1):
            for dx in (-1, 0, 1):
                y = np.clip(rows + dy, 0, valid.shape[0] - 1)
                x = np.clip(cols + dx, 0, valid.shape[1] - 1)
                sums += rgb[:, y, x]
                count += valid[y, x]
        if not count.all():
            raise ValueError(f'{missing} missing TCI pixels, including non-isolated holes')
        rgb[:, rows, cols] = (sums + count // 2) // count
    stream = BytesIO()
    Image.fromarray(rgb.transpose(1, 2, 0)).save(stream, format='WEBP', quality=90,
                                               method=4, xmp=sample.CREDIT)
    output.parent.mkdir(parents=True, exist_ok=True)
    atomic(output, stream.getvalue())
    return {'id': tile['id'], 'pixels': classes.size, 'bbox': tile['bbox'], 'sources': counts,
            'cloud': int(np.count_nonzero(np.isin(classes, CLOUD))),
            'snow': int(np.count_nonzero(classes == 11)), 'interpolated': missing,
            'bytes': output.stat().st_size}


def process(cache, target, tiles, workers, report):
    have = prefetch(cache, tiles, workers)
    # Keep GDAL handles and their environments in the same thread for
    # their entire lifetime. Only the main thread writes the ledger.
    def run(batch):
        with rasterio.Env(), ExitStack() as stack:
            datasets = inputs(cache, stack)
            results = []
            for tile in batch:
                try:
                    row = render(tile, target / (tile['id'] + '.webp'), have, *datasets)
                except (ValueError, rasterio.errors.RasterioIOError) as exc:
                    row = {'id': tile['id'], 'error': str(exc)}
                    print(row, flush=True)
                results.append(row)
            return results

    with ThreadPoolExecutor(5) as pool, report.open('a') as log:
        jobs = [pool.submit(run, tiles[i:i + 20]) for i in range(0, len(tiles), 20)]
        n = 0
        for job in as_completed(jobs):
            for row in job.result():
                print(json.dumps(row), file=log, flush=True)
                n += 1
                if n % 100 == 0 or n == len(tiles):
                    print(f'{n}/{len(tiles)} tiles', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, default=Path.home() / '.cache/camp-gallery/route-v1')
    parser.add_argument('--priority', action='store_true', help='only midpoints and stations')
    parser.add_argument('--workers', type=int, default=12, help='parallel HTTP requests')
    parser.add_argument('--force', action='store_true', help='regenerate even completed tiles')
    args = parser.parse_args()
    plan = json.loads((args.root / 'plan.json').read_text())
    target = args.root / 'tiles/route-v1'
    cache = args.root / 'image'
    cache.mkdir(exist_ok=True)
    report = cache / 'tiles.jsonl'
    points = plan['midpoints'] + plan['sites']
    priority, rest = [], []
    for tile in plan['tiles']:
        if tile['level'] not in (2, 3):
            continue
        w, s, e, n = tile['bbox']
        group = priority if any(w <= x <= e and s <= y <= n for x, y in points) else rest
        group.append(tile)
    groups = [priority] if args.priority else [priority, rest]
    rows = {}
    if report.exists():
        for line in report.read_text().splitlines():
            row = json.loads(line)
            rows[row['id']] = row
    with ThreadPoolExecutor(args.workers) as pool:
        list(pool.map(lambda scene: prepare(cache, scene), SCENES))
    with rasterio.Env(GDAL_CACHEMAX=512 * 1024 * 1024):
        for group in groups:
            pending = []
            for tile in group:
                row = rows.get(tile['id'], {})
                path = target / (tile['id'] + '.webp')
                if (args.force or row.get('bbox') != tile['bbox'] or not path.exists()
                        or row.get('pixels') != tile['pixels'] ** 2
                        or path.stat().st_size != row.get('bytes')):
                    pending.append(tile)
            if pending:
                process(cache, target, pending, args.workers, report)
    for line in report.read_text().splitlines():
        row = json.loads(line)
        rows[row['id']] = row
    failed = []
    for level in [2, 3]:
        layer = [rows[t['id']] for g in groups for t in g if t['level'] == level]
        failed.extend(row for row in layer if 'error' in row)
        good = [row for row in layer if 'error' not in row]
        pixels = sum(row['pixels'] for row in good)
        clouds = sum(row['cloud'] for row in good)
        size = sum(row['bytes'] for row in good)
        print(f'L{level}: {len(good)}/{len(layer)}, {size:,} bytes, '
              f'{clouds:,}/{pixels:,} SCL cloud/shadow ({clouds / max(1, pixels):.5%})')
    atomic(cache / 'missing.json', json.dumps(failed, indent=2).encode())
    if failed:
        raise SystemExit(f'{len(failed)} incomplete tiles; see {cache / "missing.json"}')


if __name__ == '__main__':
    main()
