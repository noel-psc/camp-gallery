"""Generate L1: python scripts/collaborative_overview.py (requires Pillow and requests).

EOxCloudless 2016, https://cloudless.eox.at by EOX IT Services GmbH
(Contains modified Copernicus Sentinel data 2016), CC BY 4.0.
https://creativecommons.org/licenses/by/4.0/ — cropped, resampled and encoded.
Keep the original JPEG cache local. Publish the attribution with the map.
"""
from concurrent.futures import ThreadPoolExecutor
from io import BytesIO
import json
from math import ceil, floor
from pathlib import Path
from threading import local
import time

from PIL import Image
import requests

ROOT = Path.home() / '.cache/camp-gallery/route-v1'
CACHE = ROOT / 'overview'
OUTPUT = ROOT / 'tiles/route-v1'
# WGS84 matrix 10: 2048 x 1024 tiles, NW origin (-180, 90), ~76 m latitude.
URL = 'https://tiles.maps.eox.at/wmts/1.0.0/s2cloudless/default/WGS84/10'
SCALE = 2048 * 256 / 360
THREAD = local()
CREDIT = b'''<x:xmpmeta xmlns:x="adobe:ns:meta/">
<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
<rdf:Description rdf:about="" xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:rights><rdf:Alt><rdf:li xml:lang="x-default">EOxCloudless https://cloudless.eox.at by EOX IT Services GmbH (Contains modified Copernicus Sentinel data 2016), CC BY 4.0 https://creativecommons.org/licenses/by/4.0/; cropped, resampled and encoded as WebP.</rdf:li></rdf:Alt></dc:rights>
</rdf:Description></rdf:RDF></x:xmpmeta>'''


def fetch(key):
    x, y = key
    path = CACHE / f'{x}-{y}.jpg'
    if path.exists():
        return path
    if not hasattr(THREAD, 'session'):
        THREAD.session = requests.Session()
    for attempt in range(5):
        try:
            response = THREAD.session.get(f'{URL}/{y}/{x}.jpg', timeout=(10, 30))
            response.raise_for_status()
            data = response.content
            with Image.open(BytesIO(data)) as image:
                if image.format != 'JPEG' or image.size != (256, 256):
                    raise ValueError(f'Unexpected tile: {response.url}')
                image.load()
            break
        except (requests.RequestException, OSError):
            if attempt == 4:
                raise
            time.sleep(2 ** attempt)
    tmp = path.with_suffix('.part')
    tmp.write_bytes(data)
    tmp.replace(path)
    return path


def region(tile):
    west, south, east, north = tile['bbox']
    left, right = (west + 180) * SCALE, (east + 180) * SCALE
    top, bottom = (90 - north) * SCALE, (90 - south) * SCALE
    # Include neighboring pixels for the Lanczos kernel at every shared edge.
    pad = ceil(3 * max(1, (right - left) / tile['pixels'], (bottom - top) / tile['pixels']))
    xs = range(floor((left - pad) / 256), ceil((right + pad) / 256))
    ys = range(floor((top - pad) / 256), ceil((bottom + pad) / 256))
    x0, y0 = xs.start * 256, ys.start * 256
    return xs, ys, (left - x0, top - y0, right - x0, bottom - y0)


def generate(tile, path, sources):
    xs, ys, box = region(tile)
    mosaic = Image.new('RGB', (256 * len(xs), 256 * len(ys)))
    for row, y in enumerate(ys):
        for col, x in enumerate(xs):
            with Image.open(sources[x, y].result()) as image:
                mosaic.paste(image, (256 * col, 256 * row))
    # Fractional source box specifies outer edges, not pixel centers.
    result = mosaic.resize((tile['pixels'],) * 2, Image.Resampling.LANCZOS, box)
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix('.webp.part')
    result.save(tmp, 'WEBP', quality=90, method=5, xmp=CREDIT)
    tmp.replace(path)


def main():
    CACHE.mkdir(parents=True, exist_ok=True)
    tiles = [t for t in json.loads((ROOT / 'plan.json').read_text())['tiles'] if t['level'] == 1]
    jobs = [(t, OUTPUT / (t['id'] + '.webp')) for t in tiles]
    sources = {}
    failed = 0
    with ThreadPoolExecutor(max_workers=6) as pool, (CACHE / 'missing.log').open('w') as log:
        for tile, path in jobs:
            if not path.exists():
                xs, ys, _ = region(tile)
                for y in ys:
                    for x in xs:
                        if (x, y) not in sources:
                            sources[x, y] = pool.submit(fetch, (x, y))
        print(f'{len(sources)} source tiles', flush=True)
        for i, (tile, path) in enumerate(jobs, 1):
            if not path.exists():
                try:
                    generate(tile, path, sources)
                except (OSError, ValueError) as error:
                    failed += 1
                    print(tile['id'], error, file=log, flush=True)
            if i == 19 or i % 50 == 0 or i == len(jobs):
                print(f'{i}/{len(jobs)}, missing {failed}', flush=True)
    print('WebP bytes:', sum(p.stat().st_size for _, p in jobs if p.exists()))
    print('Cache bytes:', sum(p.stat().st_size for p in CACHE.iterdir()))
    if failed:
        raise SystemExit('Incomplete coverage; see overview/missing.log and rerun')


if __name__ == '__main__':
    main()
