"""Generate north-up station textures: uv run --python 3.13 --with rasterio --with pillow python scripts/sample-collaborative-imagery.py

Contains modified Copernicus Sentinel data 2024 (Sentinel-2 MSI L2A).
https://sentinels.copernicus.eu/documents/247904/690755/Sentinel_Data_Legal_Notice
COGs: https://registry.opendata.aws/sentinel-2-l2a-cogs/
STAC: https://earth-search.aws.element84.com/v1/collections/sentinel-2-l2a/items/{id}
"""
from concurrent.futures import ThreadPoolExecutor
from importlib import import_module

import numpy as np
from PIL import Image
import rasterio
from rasterio.enums import Resampling
from rasterio.transform import from_bounds
from rasterio.vrt import WarpedVRT


detail = import_module('sample-collaborative-detail')
SIZE = 1024
CREDIT = b'''<x:xmpmeta xmlns:x="adobe:ns:meta/">
<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
<rdf:Description rdf:about="" xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:rights><rdf:Alt><rdf:li xml:lang="x-default">Contains modified Copernicus Sentinel data 2024</rdf:li></rdf:Alt></dc:rights>
<dc:source>https://registry.opendata.aws/sentinel-2-l2a-cogs/</dc:source>
</rdf:Description></rdf:RDF></x:xmpmeta>'''
ROOT = 'https://sentinel-cogs.s3.us-west-2.amazonaws.com/sentinel-s2-l2a-cogs'
# Pin low-cloud Earth Search acquisitions, one pass per station to avoid seasonal seams.
# Satellite, acquisition date, MGRS tiles in mosaic priority order.
SCENES = {
    1: ('S2B', '20241030', ['50SKA']),
    2: ('S2B', '20241023', ['49SFS', '49SGS', '49SFT', '49SGT']),
    3: ('S2A', '20240514', ['49SDT']),
    4: ('S2B', '20241022', ['48SWC', '48SXC']),
    5: ('S2B', '20241022', ['48SWE', '48SXE']),
    6: ('S2B', '20241022', ['48SWE']),
    7: ('S2B', '20241022', ['48SYD', '48SYE', '48SXD', '48SXE']),
    8: ('S2B', '20241022', ['48SXD', '48SXE']),
    9: ('S2A', '20241024', ['49SBA', '49SCA', '49SBB']),
    10: ('S2A', '20241024', ['49SCB', '49SDB', '49SCA', '49SDA']),
}


def warp(base, asset, transform, overview, resampling):
    # Request ~40 m COG overviews over HTTP, close to the 42–45 m output spacing.
    with rasterio.open(f'{base}/{asset}.tif', overview_level=overview) as src:
        with WarpedVRT(src, crs='EPSG:4326', transform=transform, width=SIZE, height=SIZE,
                       resampling=resampling, src_nodata=0, nodata=0) as vrt:
            return vrt.read()


def generate(station):
    no, lon, lat = station
    # Match the station DEM's geographic bounds. UV edges are raster edges.
    transform = from_bounds(lon - .24, lat - .20, lon + .24, lat + .20, SIZE, SIZE)
    satellite, date, tiles = SCENES[no]
    rgb = np.zeros((3, SIZE, SIZE), dtype=np.uint8)
    classes = np.zeros((SIZE, SIZE), dtype=np.uint8)
    with rasterio.Env(GDAL_DISABLE_READDIR_ON_OPEN='EMPTY_DIR', GDAL_HTTP_MAX_RETRY='3'):
        for tile in tiles:
            scene = f'{satellite}_{tile}_{date}_0_L2A'
            base = f'{ROOT}/{tile[:2]}/{tile[2]}/{tile[3:]}/{date[:4]}/{int(date[4:6])}/{scene}'
            image = warp(base, 'TCI', transform, 1, Resampling.cubic)
            scl = warp(base, 'SCL', transform, 0, Resampling.nearest)[0]
            take = (classes == 0) & (scl > 0) & image.any(axis=0)
            np.copyto(rgb, image, where=take)
            np.copyto(classes, scl, where=take)
    if not classes.all():
        raise ValueError(f'Station {no}: incomplete coverage')
    # SCL cloud shadow, medium/high probability cloud and thin cirrus.
    cloud = np.isin(classes, [3, 8, 9, 10]).mean()
    if cloud > .0005:  # Require at least 99.95% of the crop clear of these classes.
        raise ValueError(f'Station {no}: {cloud:.3%} cloud/shadow; select a clearer pass')
    path = detail.STATIC / 'vendor/detail' / f'{no}.webp'
    Image.fromarray(rgb.transpose(1, 2, 0)).save(path, quality=90, method=6, xmp=CREDIT)
    print(f'{path.name}: {date}, SCL cloud/shadow {cloud:.4%}, {path.stat().st_size} bytes', flush=True)


def main():
    (detail.STATIC / 'vendor/detail').mkdir(parents=True, exist_ok=True)
    with ThreadPoolExecutor(max_workers=4) as pool:
        list(pool.map(generate, detail.stations()))


if __name__ == '__main__':
    main()
