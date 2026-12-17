"""Build the 50 m release offline from the retained 2025 survey and its SCL masks."""
from contextlib import ExitStack
import json
from pathlib import Path
from shutil import copyfile

import numpy as np
from PIL import Image, ImageFilter
import rasterio
from rasterio.warp import transform_bounds

import collaborative_imagery as imagery
import collaborative_overview as overview
from collaborative_pack import ROOT

SOURCE = ROOT.parent / 'route-geo' / 'source'
SURFACE_METRES = 50
TILES = 'tiles/route-v1'
CREDIT = imagery.sample.CREDIT.replace(b'2024', b'2025')
MIXED = overview.CREDIT.replace(b'cropped,', b'combined with modified Copernicus Sentinel data 2025, cropped,')


def surface(image, classes, side):
    # Bare ground only. Neither brightness nor blue shadows on snow indicate roofs.
    rgb = np.asarray(image, dtype=np.float32)
    r, g, b = rgb.transpose(2, 0, 1)
    weight = np.clip((b - np.maximum(r, g) - 15)/32, 0, 1)
    weight *= (classes == 5) & (r < 140) & (g < 170)
    size = (side, side)
    if not weight.any():
        return image.resize(size, Image.Resampling.LANCZOS)
    # The roof colour neighbourhood spans about 130 m at either source scale.
    local = image.filter(ImageFilter.GaussianBlur(130 * image.width / (side * SURFACE_METRES)))
    neutral = np.minimum(np.asarray(local), [120, 114, 95])
    adjusted = Image.fromarray(np.uint8(np.clip(rgb + (neutral-rgb)*weight[..., None]*.94, 0, 255)))
    if image.size == size:
        return adjusted
    # Protect snow even if a neighbouring blue pixel falls in the Lanczos footprint.
    snow = Image.fromarray(np.uint8(classes == 11)*255)
    zone = snow.resize(size, Image.Resampling.BOX).filter(ImageFilter.MaxFilter(7))
    ref = np.asarray(image.resize(size, Image.Resampling.LANCZOS))
    protect = (ref[:, :, 0] >= 140) | (ref[:, :, 1] >= 170) | (np.asarray(zone) > 0)
    result = np.array(adjusted.resize(size, Image.Resampling.LANCZOS))
    result[protect] = ref[protect]
    return Image.fromarray(result)


def harmonize(image, classes, dates, radius):
    # Match local land colours on opposite sides of a date seam. Blur only
    # statistics, never the terrain texture. Ignore water, highlights and snow.
    pixels = np.asarray(image)
    land = np.isin(classes, [2, 4, 5, 7]) & (pixels.max(axis=2) < 140)
    result = pixels.copy()

    def average(mask):
        blur = ImageFilter.GaussianBlur(radius)
        count = np.asarray(Image.fromarray(np.uint8(mask)*255).filter(blur), dtype=np.float32)
        total = Image.fromarray(pixels * mask[..., None]).filter(blur)
        return count, np.asarray(total) * (255 / np.maximum(count, 1))[..., None]

    count, common = average(land)
    for date in np.unique(dates):
        area = (dates == date) & land
        if area.sum() < (radius/4)**2:
            continue
        own, mean = average(area)
        valid = area & (own > 15) & (count-own > 3)
        # Scale chromatic differences without turning dark slopes into flat grey.
        gain = np.clip((common[valid]+4)/(mean[valid]+4), .55, 1.85)
        result[valid] = np.clip(np.rint((pixels[valid]+4.)*gain-4), 0, 255)
    return Image.fromarray(result)


def survey(tile, row, masks):
    key = tile['id']
    path = SOURCE / TILES / (key + '.webp')
    if row['bbox'] != tile['bbox'] or row['bytes'] != path.stat().st_size:
        raise ValueError(f'Wrong source tile: {key}')
    with Image.open(path) as image:
        if image.width**2 != row['pixels'] or image.width != image.height:
            raise ValueError(f'Wrong source dimensions: {key}')
        # render() records contributors in the original, first-clear priority order.
        inputs = [masks[s] for s in row['sources']]
        owners, classes = imagery.mosaic(inputs, dict(tile, pixels=image.width))
        days = [s.split('_')[2] for s in row['sources']]
        if len(set(days)) > 1:
            dates = np.array([0, *map(int, days)])[owners]
            image = harmonize(image, classes, dates, round(2800 * image.width / (SURFACE_METRES * tile['pixels'])))
        return surface(image, classes, tile['pixels'])


def save(image, key, credit=CREDIT):
    dest = ROOT / TILES / (key + '.webp')
    image.save(dest, 'WEBP', quality=90, method=4, xmp=credit)


def feather(x, y, coverage, side):
    # Taper only along the outer boundary of the corridor, including concave corners.
    halo = Image.new('L', (3*side, 3*side))
    for dy in range(3):
        for dx in range(3):
            if (x+dx-1, y+dy-1) not in coverage:
                continue
            halo.paste(255, (dx*side, dy*side, (dx+1)*side, (dy+1)*side))
    blurred = halo.filter(ImageFilter.GaussianBlur(side/10)).crop((side, side, 2*side, 2*side))
    return blurred.point(lambda v: max(0, 2*v-255))


def wide(tile, coverage):
    key = tile['id']
    source = SOURCE / TILES / (key + '.webp')
    # One overview tile spans three L2 rows and columns. Resample the mosaic
    # once, rather than rounding each third of 544 to an integer independently.
    x0, y0 = tile['x']*3, tile['y']*3
    cells = [(x, y) for y in range(y0, y0+3) for x in range(x0, x0+3) if (x, y) in coverage]
    if not cells:
        copyfile(source, ROOT / TILES / (key + '.webp'))
        return
    side = coverage[cells[0]]['pixels']
    with Image.open(source) as original:
        width = round((tile['c1']-tile['c0'])*side/8)
        height = round((tile['r1']-tile['r0'])*side/8)
        mosaic = original.resize((width, height), Image.Resampling.BILINEAR)
        alpha = Image.new('L', mosaic.size)
        for x, y in cells:
            pos = ((x-x0)*side, (y-y0)*side)
            with Image.open(ROOT / TILES / f'2/{x}/{y}.webp') as image:
                mosaic.paste(image, pos)
            alpha.paste(feather(x, y, coverage, side), pos)
        cover = mosaic.resize(original.size, Image.Resampling.LANCZOS)
        save(Image.composite(cover, original, alpha.resize(original.size)), key, MIXED)


def main():
    plan = json.loads((ROOT/'plan.json').read_text())['tiles']
    tiles = {t['id']: t for t in plan}
    rows = {row['id']: row for row in map(json.loads, (SOURCE/'image/tiles.jsonl').read_text().splitlines())}
    coverage = {(t['x'], t['y']): t for t in plan if t['level'] == 2}
    for key in tiles:
        dest = ROOT / TILES / (key + '.bin')
        dest.parent.mkdir(parents=True, exist_ok=True)
        copyfile(SOURCE / TILES / (key + '.bin'), dest)
    with rasterio.Env(GDAL_CACHEMAX=160*1024**2), ExitStack() as stack:
        masks = {}
        for s in {s for row in rows.values() for s in row['sources']}:
            if not s.split('_')[2].startswith('2025'):
                raise ValueError(f'Unexpected scene year: {s}')
            src = stack.enter_context(rasterio.open(SOURCE/'image'/f'{s}_SCL.tif'))
            masks[s] = (src, transform_bounds(src.crs, 'EPSG:4326', *src.bounds))
        for n, ((x, y), parent) in enumerate(coverage.items(), 1):
            key = parent['id']
            image = survey(parent, rows[key], masks)
            for dy in range(2):
                for dx in range(2):
                    child = f'3/{2*x+dx}/{2*y+dy}'
                    if child not in tiles:
                        continue
                    fine = survey(tiles[child], rows[child], masks)
                    if fine.width*2 != image.width:
                        raise ValueError(f'Parent and child sampling differ: {key}')
                    image.paste(fine, (dx*fine.width, dy*fine.height))
                    save(fine, child)
            save(image, key)
            if n % 50 == 0 or n == len(coverage):
                print(f'{n}/{len(coverage)} corridor tiles', flush=True)
    for tile in plan:
        if tile['level'] == 1:
            wide(tile, coverage)


if __name__ == '__main__':
    main()
