import sys
import unittest
from pathlib import Path

import numpy as np
from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / 'scripts'))
from collaborative_surface import feather, harmonize, surface


class SurfaceTest(unittest.TestCase):
    def test_blue_roof_but_not_water_shadow_or_snow(self):
        rgb = np.full((60, 60, 3), [75, 88, 55], dtype=np.uint8)
        rgb[6:54, 6:54] = [44, 78, 201]
        rgb[24:36, 24:36] = [215, 228, 255]
        image = Image.fromarray(rgb)
        for side in [60, 20, 12]:
            raw = np.asarray(image.resize((side, side), Image.Resampling.LANCZOS))
            classes = np.full((60, 60), 5, dtype=np.uint8)
            changed = np.asarray(surface(image, classes, side))
            self.assertLess(changed[side//4, side//4, 2], 130)
            bright = raw[:, :, 0] >= 140
            np.testing.assert_array_equal(changed[bright], raw[bright])
            for category in [2, 4, 6, 11]:
                classes.fill(category)
                np.testing.assert_array_equal(surface(image, classes, side), raw)

    def test_snow_edge_survives_resampling_next_to_roofs(self):
        image = Image.new('RGB', (90, 90), (55, 75, 222))
        classes = np.full((90, 90), 5, dtype=np.uint8)
        classes[:, :45] = 11
        for side in (30, 18):
            out = np.asarray(surface(image, classes, side))
            ref = np.asarray(image.resize((side, side), Image.Resampling.LANCZOS))
            np.testing.assert_array_equal(out[:, :side//2], ref[:, :side//2])
            self.assertLess(out[side//2, 3*side//4, 2], 140)

    def test_date_boundary_preserves_snow_and_land_detail(self):
        rgb = np.full((100, 100, 3), [55, 80, 40], dtype=np.uint8)
        rgb[:, 50:] = [85, 60, 40]
        rgb[25, 49] = [200, 220, 250]
        classes = np.full((100, 100), 4, dtype=np.uint8)
        classes[25, 49] = 11
        dates = np.indices(classes.shape)[1] >= 50
        out = np.asarray(harmonize(Image.fromarray(rgb), classes, dates, 10))
        self.assertLess(abs(int(out[50, 49, 0])-int(out[50, 50, 0])), 6)
        np.testing.assert_array_equal(out[25, 49], rgb[25, 49])
        np.testing.assert_array_equal(out[:, 0], rgb[:, 0])

    def test_fade_only_at_outside_edges(self):
        mask = np.asarray(feather(0, 0, {(0, 0), (1, 0)}, 100))
        self.assertLess(mask[50, 0], 25)
        self.assertTrue(25 < mask[50, 8] < 240)
        self.assertEqual(mask[50, -1], 255)
        self.assertEqual(mask[50, 50], 255)
