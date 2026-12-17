"""Validate every route tile, then seal a local upload manifest (no network)."""
import hashlib
import json
from pathlib import Path
import struct

from PIL import Image

ROOT = Path.home() / '.cache/camp-gallery/route-geo-50m'
INDEX = Path(__file__).resolve().parents[1] / 'web/static/map-route-v1.json'


def check_height(data, n):
    w, h, lo, hi = struct.unpack_from('<4H', data)
    if (w, h) != (n, n) or len(data) != 8 + n*n*2 or not 0 <= lo <= hi <= 9000:
        raise ValueError('invalid DEM header')
    row = 2*n
    grid = memoryview(data)[8:]
    return (bytes(grid[:row]), bytes(grid[-row:]),
            b''.join(grid[i:i+2] for i in range(0, len(grid), row)),
            b''.join(grid[i:i+2] for i in range(row-2, len(grid), row)))


def main():
    plan = json.loads((ROOT / 'plan.json').read_text())['tiles']
    if sorted(t['id'] for t in plan) != json.loads(INDEX.read_text()):
        raise ValueError('local plan and website coverage differ')
    files, edges, missing = {}, {}, []
    for t in plan:
        for ext in ('webp', 'bin'):
            key = f"{t['id']}.{ext}"
            path = ROOT / 'tiles/route-v1' / key
            if not path.is_file():
                missing.append(key)
                continue
            data = path.read_bytes()
            if ext == 'bin':
                edges[t['level'], t['x'], t['y']] = check_height(data, t['samples'])
            else:
                with Image.open(path) as image:
                    image.load()
                    if image.format != 'WEBP' or image.size != (t['pixels'],)*2:
                        raise ValueError(f'{key}: wrong image format or dimensions')
            files[key] = {'bytes': len(data), 'sha256': hashlib.sha256(data).hexdigest()}
            if ext == 'webp':
                files[key]['width'] = t['pixels']
    joins = 0
    for (z, x, y), (north, south, west, east) in edges.items():
        for shared, neighbor, idx in [(east, (z, x+1, y), 2), (south, (z, x, y+1), 0)]:
            if neighbor in edges:
                if shared != edges[neighbor][idx]:
                    raise ValueError(f'discontinuous DEM: {neighbor}')
                joins += 1
    for level in '123':
        sizes = [f['bytes'] for name, f in files.items() if name.startswith(level+'/')]
        print(f'L{level}: {len(sizes)} files, {sum(sizes):,} bytes')
    print(f'{joins} shared edges, {len(files)} files, {sum(f["bytes"] for f in files.values()):,} bytes')
    if missing:
        raise SystemExit(f'{len(missing)} missing files, first: {missing[:4]}')
    tmp = ROOT / 'manifest.tmp'
    tmp.write_text(json.dumps(files, sort_keys=True))
    tmp.replace(ROOT / 'manifest.json')


if __name__ == '__main__':
    main()
