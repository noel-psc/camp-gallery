"""Manual Chrome smoke test against an isolated, temporary HTTP instance."""
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from urllib.error import URLError
from urllib.request import urlopen

from playwright.sync_api import expect, sync_playwright


def view(page):
    expect(page.locator('#collaborative-map-stage')).to_have_attribute('data-moving', 'false', timeout=30000)
    return page.evaluate('window.CollaborativeMap3D.getView()')


def drag_map(page, touch):
    stage = page.locator('#collaborative-map-stage')
    def drag_origin():
        # Selecting the touch mode can scroll the canvas below the toolbar.
        stage.evaluate('el => el.scrollIntoView({block:"center", behavior:"instant"})')
        box = stage.bounding_box()
        return box['x'] + box['width'] * 0.35, box['y'] + box['height'] * 0.87
    start = view(page)
    if touch:
        session = page.context.new_cdp_session(page)
        def swipe():
            x, y = drag_origin()
            for kind, dx in [('touchStart', 0), ('touchMove', 22), ('touchMove', 45), ('touchEnd', 45)]:
                points = [] if kind == 'touchEnd' else [{'x': x + dx, 'y': y}]
                session.send('Input.dispatchTouchEvent', {'type': kind, 'touchPoints': points})
        swipe()
    else:
        x, y = drag_origin()
        page.mouse.move(x, y)
        page.mouse.down()
        page.mouse.move(x + 45, y, steps=3)
        page.mouse.up()
    panned = view(page)
    assert abs(start['center'][0] - panned['center'][0]) > 0.01, (start, panned)
    assert abs(start['direction'][0] - panned['direction'][0]) < 0.001
    if touch:
        page.click('#collaborative-touch-orbit')
        swipe()
        page.click('#collaborative-touch-orbit')
        session.detach()
    else:
        page.mouse.down(button='right')
        page.mouse.move(x + 30, y, steps=3)
        page.mouse.up(button='right')
    rotated = view(page)
    assert abs(panned['direction'][0] - rotated['direction'][0]) > 0.01
    return rotated


def open_sandbox(page, share):
    page.goto(share)
    expect(page.locator('[aria-controls="collaborative-sandbox"]')).to_have_attribute('aria-pressed', 'true')
    expect(page.locator('#collaborative-sandbox')).to_be_visible()
    expect(page.locator('#collaborative-course')).to_be_hidden()


def watch_resolution(stage):
    # Check the backing buffer throughout the transition. Measuring only the
    # last frame misses a full-canvas drop in resolution while tiles settle.
    stage.evaluate('''el => {
        const canvas = el.querySelector('canvas');
        window.mapSizes = [[canvas.width, canvas.height]];
        window.detailFrames = [];
        const observer = new MutationObserver(() => {
            window.mapSizes.push([canvas.width, canvas.height]);
            if (el.dataset.level === '3' && el.dataset.moving === 'false' && el.dataset.orbit === 'false') {
                window.detailFrames.push(Number(el.dataset.triangles));
            }
        });
        observer.observe(canvas, {attributes: true, attributeFilter: ['width', 'height']});
        observer.observe(el, {attributes: true, attributeFilter: ['data-triangles']});
    }''')


def check_resolution(stage):
    sizes = stage.evaluate('''() => new Promise(resolve => requestAnimationFrame(() =>
        requestAnimationFrame(() => resolve(window.mapSizes))))''')
    assert all(size == sizes[0] for size in sizes), ('map resolution changed during loading', sizes)


def check_lighting(page, share):
    from io import BytesIO
    from PIL import Image

    stage = page.locator('#collaborative-map-stage')
    button = page.locator('#collaborative-toggle-contours')
    legend = page.locator('#collaborative-contour-note')
    for width in [1360, 390]:
        page.set_viewport_size({'width': width, 'height': 860})
        open_sandbox(page, share)
        expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
        expect(button).to_have_attribute('aria-pressed', 'false')
        expect(legend).to_be_hidden()
        expect(stage).to_have_attribute('data-relief', '3')
        expect(stage.locator('.collaborative-3d-label:visible')).to_have_count(10)
        bands = page.get_by_role('button', name='分层设色', exact=True)
        key = page.locator('#route-elevation-key')
        expect(key).to_be_hidden()
        overview = view(page)
        bands.click()
        expect(bands).to_have_attribute('aria-pressed', 'true')
        expect(key).to_be_visible()
        flat = page.locator('#collaborative-elevation')
        sheet = flat.locator('canvas')
        expect(sheet).to_have_attribute('data-settled', 'true')
        expect(stage).to_be_hidden()
        expect(page.locator('#route-settings')).to_be_hidden()
        expect(page.locator('.route-layers')).to_be_hidden()
        assert sheet.evaluate('el => Boolean(el.getContext("2d"))')
        scale = flat.locator('.route-map-scale')
        step = flat.locator('.route-contour-step')
        initial_scale = scale.inner_text()
        initial_step = int(step.inner_text().split()[1])
        expect(flat.get_by_role('button', name='缩小地图')).to_be_disabled()
        ticks = key.locator('small')
        assert ticks.evaluate_all('''els => els.every((el, i) => !i ||
            els[i-1].getBoundingClientRect().right < el.getBoundingClientRect().left)''')
        # Check rendered pixels, not just the presence of a legend.
        from PIL import ImageColor
        colors = key.locator('.route-elevation-scale > span').evaluate_all(
            'els => els.map(el => getComputedStyle(el).backgroundColor)')
        image = Image.open(BytesIO(sheet.screenshot())).convert('RGB')
        samples = image.resize((160, 110), Image.Resampling.NEAREST).getcolors(160 * 110)
        def visible_band(color):
            r, g, b = ImageColor.getrgb(color)
            return sum(n for n, (x, y, z) in samples if abs(x-r)+abs(y-g)+abs(z-b) < 18) > 25
        assert sum(map(visible_band, colors)) >= 4, 'terrain does not match the elevation key'
        for _ in range(3):
            flat.get_by_role('button', name='放大地图').click()
        expect(step).not_to_have_text(f'等高距 {initial_step} 米')
        expect(sheet).to_have_attribute('data-settled', 'true', timeout=30000)
        assert int(step.inner_text().split()[1]) < initial_step
        expect(scale).not_to_have_text(initial_scale)
        zoomed_scale = scale.inner_text()
        page.click('[aria-controls="collaborative-course"]')
        bands.click()
        expect(sheet).to_have_attribute('data-settled', 'true', timeout=30000)
        expect(scale).to_have_text(zoomed_scale)
        page.click('[aria-controls="collaborative-sandbox"]')
        expect(key).to_be_hidden()
        assert view(page) == overview
        quality = page.locator('#collaborative-quality')
        expect(quality).to_have_value('auto')
        play = page.locator('#collaborative-play')
        head = stage.locator('.collaborative-tour-head')
        expect(head).to_have_attribute('visibility', 'hidden')
        play.click()
        expect(page.locator('#collaborative-leg')).to_have_text('何家冲 → 独树镇')
        expect(head).to_have_attribute('visibility', 'visible')
        page.evaluate('''() => new Promise((resolve, reject) => {
            const end = performance.now() + 30000;
            function frame() {
                if (window.CollaborativeMap3D.getView().distance < 2.4) resolve();
                else if (performance.now() > end) reject(Error('tour did not approach the route'));
                else requestAnimationFrame(frame);
            }
            frame();
        })''')
        play.click()
        paused = view(page)
        expect(play).to_have_text('继续导览')
        page.evaluate('() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))')
        assert abs(view(page)['center'][0] - paused['center'][0]) < .00001
        play.click()
        page.evaluate('''x => new Promise((resolve, reject) => {
            const end = performance.now() + 30000;
            function frame() {
                if (Math.abs(window.CollaborativeMap3D.getView().center[0]-x) > .005) resolve();
                else if (performance.now() > end) reject(Error('camera stopped following the route'));
                else requestAnimationFrame(frame);
            }
            frame();
        })''', paused['center'][0])
        page.click('#collaborative-stop')
        expect(head).to_have_attribute('visibility', 'hidden')
        page.click('#collaborative-zoom-reset')
        view(page)
        page.click('.collaborative-order-btn[data-station-no="3"]')
        # The renderer suspends when scrolling to the selector hides the map.
        stage.scroll_into_view_if_needed()
        view(page)
        watch_resolution(stage)
        page.click('#collaborative-detail')
        view(page)
        if stage.get_attribute('data-route-index'):
            expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
            expect(stage).to_have_attribute('data-level', '3')
        else:
            expect(stage).to_have_attribute('data-imagery', 'ready', timeout=30000)
        check_resolution(stage)
        for angle in (0, 180):
            if angle:
                page.evaluate('window.CollaborativeMap3D.rotateBy(180)')
            image = Image.open(BytesIO(stage.locator('canvas').screenshot())).convert('RGB')
            arrows = stage.locator('.collaborative-route-arrows path:first-child').get_attribute('d')
            assert arrows and 'NaN' not in arrows, (width, angle, 'missing route direction')
            if angle:
                assert arrows != initial_arrows, 'arrows did not follow camera'
            else:
                initial_arrows = arrows
            w, h = image.size
            if stage.get_attribute('data-route-index'):
                # The course crosses this valley from side to side. A ground-plane
                # ribbon used to disappear on steep slopes, especially on phones.
                valley = image.crop((w//10, h//5, w*9//10, h*4//5))
                pixels = valley.load()
                def is_red(rgb):
                    r, g, b = rgb
                    return r > 135 and r > 1.5 * max(g, b)
                red = sum(any(is_red(pixels[x, y]) for y in range(valley.height)) for x in range(valley.width))
                assert red > valley.width * .95, (width, angle, 'broken course line')
            # Exclude the toolbar, station label and gesture hint. Flat grey
            # must not pass as visible terrain just because it isn't black.
            hist = image.crop((w//10, h//5, w*9//10, h*2//5)).convert('L').histogram()
            n = sum(hist)
            assert sum(hist[:30]) < n*.35, (width, angle, 'blocked shadows')
            assert sum(hist[240:]) < n*.10, (width, angle, 'clipped highlights')
            assert max(sum(hist[i:i+16]) for i in range(241)) < n*.85, (width, angle, 'flat terrain')
        page.click('#route-settings > summary')
        button.click()
        expect(legend).to_be_visible()
        before = view(page)
        bands.click()
        expect(key).to_be_visible()
        # A new station can move the centre latitude, changing the metric scale.
        expect(sheet).to_have_attribute('data-settled', 'true', timeout=30000)
        expect(page.locator('.collaborative-order-btn.is-active')).to_contain_text('庾家河')
        expect(button).to_be_hidden()
        page.click('[aria-controls="collaborative-sandbox"]')
        assert abs(view(page)['distance'] - before['distance']) < .001
        page.click('#collaborative-mode-model')
        expect(key).to_be_hidden()
        expect(stage).to_have_attribute('data-mode', 'model')
        expect(button).to_have_attribute('aria-pressed', 'true')
        button.click()
        page.click('#collaborative-mode-cloud')
        expect(stage).to_have_attribute('data-mode', 'cloud')
        expect(legend).to_be_hidden()
        expect(button).to_have_attribute('aria-pressed', 'false')
        before = view(page)
        if stage.get_attribute('data-route-index'):
            for value, level, metres in [('2','2',90), ('1','1',200), ('0','0',2100), ('3','3',30), ('auto','3',30)]:
                quality.select_option(value)
                expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
                expect(stage).to_have_attribute('data-level', level)
                expect(page.locator('#collaborative-detail-status')).to_contain_text(f'高程约 {metres} 米/格')
        else:
            quality.select_option('0')
            expect(stage).to_have_attribute('data-detail', 'overview')
            quality.select_option('1')
            expect(stage).to_have_attribute('data-imagery', 'ready', timeout=30000)
        assert abs(view(page)['distance'] - before['distance']) < .001
        quality.select_option('0')
        page.locator('#collaborative-relief').press('ArrowLeft')
        expect(stage).to_have_attribute('data-relief', '2')
        page.click('#collaborative-zoom-reset')
        expect(stage).to_have_attribute('data-relief', '3')
        expect(quality).to_have_value('auto')
        view(page)
        expect(stage.locator('.collaborative-3d-label:visible')).to_have_count(10)
        bands.click()
        page.click('[aria-controls="collaborative-course"]')
        expect(key).to_be_hidden()
        expect(page.locator('.collaborative-course-arrows path')).to_have_count(9)
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
        bands.click()
        expect(key).to_be_visible()
        expect(bands).to_have_attribute('aria-pressed', 'true')
        for _ in range(3):
            flat.get_by_role('button', name='缩小地图').click()
        expect(scale).to_have_text(initial_scale)
        expect(flat.get_by_role('button', name='缩小地图')).to_be_disabled()
    if stage.get_attribute('data-route-index'):
        page.set_viewport_size({'width': 1360, 'height': 900})
        open_sandbox(page, share)
        expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
        focus_snow(page)
        snow = Image.open(BytesIO(stage.locator('canvas').screenshot())).convert('L')
        hist = snow.crop((50, 100, snow.width-50, snow.height-60)).histogram()
        assert sum(hist[248:]) < sum(hist)*.05, 'clipped snow'
        assert sum(hist[190:]) > sum(hist)*.10, 'dark snow'


def check_course(page, share):
    for width, height in [(1360, 900), (390, 844)]:
        page.set_viewport_size({'width': width, 'height': height})
        open_sandbox(page, share)
        expect(page.locator('#collaborative-map-stage')).to_have_attribute('data-mode', 'cloud', timeout=30000)
        expect(page.locator('#collaborative-map-stage canvas')).to_be_visible()
        page.click('[aria-controls="collaborative-course"]')
        expect(page.locator('#collaborative-sandbox')).to_be_hidden()
        expect(page.locator('.collaborative-map-node-name')).to_have_text([
            '何家冲', '独树镇', '庾家河', '两当', '静宁', '六盘山', '四坡村', '安口窑', '永宁山', '永坪'])
        expect(page.locator('.collaborative-map-node.is-active')).to_contain_text('何家冲')
        expect(page.locator('.collaborative-course-arrows path')).to_have_count(9)
        expect(page.get_by_text('箭头指向下一站，连线不代表实际行军轨迹')).to_be_visible()
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'course-{width}.png')
        page.locator('.collaborative-map-node-ring').nth(4).click()
        for station, number, name in [(6, 5, '静宁'), (5, 6, '六盘山')]:
            if station == 5:
                page.locator('.collaborative-order-btn').nth(5).click()
            button = page.locator('.collaborative-order-btn.is-active')
            expect(button).to_have_attribute('data-station-no', str(station))
            expect(button).to_have_attribute('data-history-order', str(number))
            expect(button).to_have_attribute('data-group-no', str(number))
            expect(button.locator('strong')).to_have_text(name)
            node = page.locator('.collaborative-map-node.is-active')
            expect(node.locator('.collaborative-map-node-name')).to_have_text(name)
            expect(node.locator('.collaborative-map-node-num')).to_have_text(str(number))
            panel = page.locator(f'[data-station-panel="{station}"]')
            expect(panel).to_be_visible()
            expect(panel.locator('.collaborative-badge')).to_contain_text(f'第{number}组')
            expect(panel.locator('.collaborative-task-box')).to_contain_text(f'第{number}组')
            assert panel.locator('a').evaluate('a => a.href') == f'{share}/station/{station}'
        page.click('#collaborative-course-zoom')
        expect(page.locator('.collaborative-map-node.is-active')).to_be_in_viewport()
        assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
        page.click('#collaborative-course-zoom')
        page.click('[aria-controls="collaborative-sandbox"]')
        expect(page.locator('#collaborative-map-stage canvas')).to_be_visible()
        expect(page.locator('.collaborative-order-btn.is-active')).to_contain_text('六盘山')
        expect(page.locator('.collaborative-3d-label.is-active span')).to_have_text(['06', '六盘山(6组)'])
        expect(page.locator('.collaborative-3d-label.is-active')).to_have_accessible_name('第6站 六盘山，第6组')


def check_adjacent_tiles(page, share):
    # Drag from Jingning to Liupanshan without changing the selected station.
    page.set_viewport_size({'width': 1360, 'height': 900})
    open_sandbox(page, share)
    stage = page.locator('#collaborative-map-stage')
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
    selected = page.locator('.collaborative-order-btn[data-station-no="6"]')
    selected.click()
    view(page)
    page.click('#route-settings > summary')
    page.click('#collaborative-view-top')
    view(page)
    page.click('#collaborative-detail')
    expect(stage).to_have_attribute('data-detail', '6', timeout=30000)
    start = view(page)
    stage.scroll_into_view_if_needed()
    box = stage.bounding_box()
    x, y = box['x'] + box['width'] * 0.90, box['y'] + box['height'] * 0.33
    page.mouse.move(x, y)
    page.mouse.down()
    page.mouse.move(x - box['width'] * 0.80, y + box['height'] * 0.35, steps=7)
    page.mouse.up()
    expect(stage).to_have_attribute('data-detail', '5', timeout=30000)
    expect(stage).to_have_attribute('data-imagery', 'ready', timeout=20000)
    expect(selected).to_have_attribute('aria-pressed', 'true')
    end = view(page)
    assert abs(end['distance'] - start['distance']) < 0.001
    assert abs(end['direction'][0] - start['direction'][0]) < 0.001
    if output := os.getenv('SMOKE_SCREENSHOTS'):
        stage.screenshot(path=Path(output) / 'adjacent.png')


def check_map(page, share):
    errors = []
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.on('console', lambda message: errors.append(message.text) if 'Shader Error' in message.text else None)
    stage = page.locator('#collaborative-map-stage')
    # Returning visitors can have the old, unversioned modules cached for a day.
    page.route('**/collaborative-terrain.mjs', lambda route: route.fulfill(
        content_type='text/javascript', body='export const WORLD_W = 24;'))
    page.route('**/collaborative-detail.mjs', lambda route: route.abort())
    cloud = page.locator('#collaborative-mode-cloud')
    model = page.locator('#collaborative-mode-model')
    for width, height in [(1360, 900), (390, 844)]:
        page.set_viewport_size({'width': width, 'height': height})
        open_sandbox(page, share)
        expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
        expect(cloud).to_have_attribute('aria-pressed', 'true')
        page.click('[aria-controls="collaborative-course"]')
        expect(stage).to_be_hidden()
        page.click('[aria-controls="collaborative-sandbox"]')
        expect(stage.locator('canvas')).to_have_count(1)
        model.click()
        expect(stage).to_have_attribute('data-mode', 'model')
        expect(model).to_have_attribute('aria-pressed', 'true')
        cloud.click()
        expect(stage).to_have_attribute('data-mode', 'cloud')
        slider = page.locator('#collaborative-relief')
        expect(slider).to_have_value('3')
        page.click('#route-settings > summary')
        top = page.locator('#collaborative-view-top')
        angled = page.locator('#collaborative-view-3d')
        top.press('Enter')
        expect(top).to_have_attribute('aria-pressed', 'true')
        expect(angled).to_have_attribute('aria-pressed', 'false')
        assert view(page)['direction'][1] > .98
        page.click('#collaborative-zoom-reset')
        expect(angled).to_have_attribute('aria-pressed', 'true')
        expect(top).to_have_attribute('aria-pressed', 'false')
        slider.press('Home')
        expect(stage).to_have_attribute('data-relief', '1')
        before = drag_map(page, width == 390)
        page.click('#collaborative-detail')
        expect(stage).to_have_attribute('data-detail', '1', timeout=30000)
        close = view(page)
        assert close['distance'] < before['distance'] / 10
        assert abs(close['direction'][0] - before['direction'][0]) < 0.001
        expect(stage.locator('.collaborative-3d-label[data-station-no="1"]')).to_be_visible()
        if width == 1360:
            page.evaluate('window.CollaborativeMap3D.zoomBy(5)')
            expect(stage).to_have_attribute('data-detail', 'overview', timeout=15000)
            outside = view(page)
            assert abs(outside['distance'] - close['distance'] * 5) < 0.01
            assert abs(outside['center'][0] - close['center'][0]) < 0.01
            page.evaluate('window.CollaborativeMap3D.zoomBy(0.2)')
            expect(stage).to_have_attribute('data-detail', '1', timeout=20000)
        expect(stage).to_have_attribute('data-imagery', 'ready', timeout=20000)
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            stage.screenshot(path=Path(output) / f'cloud-{width}.png')
        slider.press('End')
        expect(stage).to_have_attribute('data-relief', '11')
        model.click()
        expect(stage).to_have_attribute('data-mode', 'model')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'detail-{width}.png')
        page.click('#collaborative-detail')
        expect(stage).to_have_attribute('data-detail', 'overview', timeout=20000)
        after = view(page)
        for key in ('center', 'direction'):
            assert all(abs(a-b) < 0.001 for a, b in zip(before[key], after[key])), (before, after)
        assert abs(before['distance'] - after['distance']) < 0.001
        page.click('#collaborative-zoom-reset')
        expect(stage).to_have_attribute('data-detail', 'overview')
        expect(slider).to_have_value('3')
        cloud.click()
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'map-{width}.png')
    check_adjacent_tiles(page, share)
    page.route('**/detail/1.bin*', lambda route: route.abort())
    open_sandbox(page, share)
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
    page.click('#collaborative-detail')
    expect(stage).to_have_attribute('data-detail', 'failed', timeout=20000)
    assert view(page)['distance'] < 2
    expect(stage.locator('.collaborative-3d-label[data-station-no="1"]')).to_be_visible()
    assert not errors, errors
    normal = '**/map-normal.webp*'
    satellite = '**/map-satellite.webp*'
    page.route(normal, lambda route: route.abort())
    open_sandbox(page, share)
    expect(stage).to_have_attribute('data-normal', 'failed', timeout=20000)
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
    page.unroute(normal)
    page.route(satellite, lambda route: route.abort())
    open_sandbox(page, share)
    expect(stage).to_have_attribute('data-cloud', 'failed', timeout=20000)
    expect(stage).to_have_attribute('data-mode', 'model')
    page.unroute(satellite)
    page.click('#collaborative-texture-retry')
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
    page.set_viewport_size({'width': 1360, 'height': 900})
    page.route('**/collaborative-detail.mjs?*', lambda route: route.abort())
    page.goto(share)
    expect(page.locator('#collaborative-map-status')).to_contain_text('三维沙盘加载失败')
    expect(page.get_by_role('link', name='重试沙盘')).to_be_visible()
    expect(page.locator('#collaborative-course')).to_be_visible()
    page.click('.collaborative-order-btn[data-station-select="2"]')
    expect(page.locator('[data-station-panel="2"]')).to_be_visible()


def focus_snow(page):
    stage = page.locator('#collaborative-map-stage')
    page.click('#route-settings > summary')
    page.click('#collaborative-view-top')
    view(page)
    stage.scroll_into_view_if_needed()
    box = stage.bounding_box()
    x, y = box['x'] + box['width']/2, box['y'] + box['height']/2
    def pan(dx, dy):
        page.mouse.move(x-dx/2, y-dy/2)
        page.mouse.down()
        page.mouse.move(x+dx/2, y+dy/2, steps=4)
        page.mouse.up()
    pan(300,182)
    for _ in range(2):
        v = view(page)
        px = box['height']/(0.6306*v['distance'])
        u, z = v['center'][0]+8.845, v['center'][2]+4.32
        pan((u*.996-z*.083)*px,(z*.996+u*.083)*px)
    page.evaluate('window.CollaborativeMap3D.zoomBy(1.8/window.CollaborativeMap3D.getView().distance)')
    expect(stage).to_have_attribute('data-level', '1', timeout=60000)
    expect(stage).to_have_attribute('data-settled', 'true', timeout=60000)
    return pan, box['width']


def check_snow_pan(page):
    stage = page.locator('#collaborative-map-stage')
    pan, width = focus_snow(page)
    start = view(page)
    stage.evaluate('''el => {
        window.levels = [];
        new MutationObserver(records => window.levels.push(...records.map(r=>r.oldValue)))
          .observe(el,{attributes:true,attributeOldValue:true,attributeFilter:['data-level']});
    }''')
    pan(width*.41,0)
    expect(stage).to_have_attribute('data-settled', 'true', timeout=60000)
    assert abs(view(page)['center'][0]-start['center'][0]) > .5
    expect(stage).to_have_attribute('data-level', '1')
    # Move well beyond the original padded batch. A level-0 frame at any
    # point, including while the mouse is down, would change the snow cover.
    for _ in range(4):
        pan(-width*.78,0)
        expect(stage).to_have_attribute('data-settled', 'true', timeout=60000)
        expect(stage).to_have_attribute('data-level', '1')
    assert view(page)['center'][0]-start['center'][0] > 3
    assert page.evaluate('window.levels.every(level => level === "1")'), 'visible snow changed survey during pan'


def check_low_angle(page, touch):
    stage = page.locator('#collaborative-map-stage')
    stage.scroll_into_view_if_needed()
    box = stage.bounding_box()
    x, y = box['x'] + box['width']*.42, box['y'] + box['height']*.51
    start = view(page)
    dy = -int(box['height']*.15)
    # Compare the same stationary camera immediately before and after release.
    canvas = stage.locator('canvas')
    full_width = canvas.evaluate('el=>el.width')
    def held_frame():
        expect(stage).to_have_attribute('data-orbit', 'true', timeout=15000)
        assert abs(page.evaluate('window.CollaborativeMap3D.getView().direction[1]') - start['direction'][1]) > .1
        assert stage.get_attribute('data-level') == '3'
        return canvas.screenshot()
    if touch:
        page.click('#collaborative-touch-orbit')
        session = page.context.new_cdp_session(page)
        for kind, offset in [('touchStart', 0), ('touchMove', dy/2), ('touchMove', dy), ('touchEnd', dy)]:
            points = [] if kind == 'touchEnd' else [{'x': x, 'y': y+offset}]
            if kind == 'touchEnd':
                held = held_frame()
            session.send('Input.dispatchTouchEvent', {'type': kind, 'touchPoints': points})
        session.detach()
        page.click('#collaborative-touch-orbit')
    else:
        page.mouse.move(x, y)
        page.mouse.down(button='right')
        page.mouse.move(x, y+dy, steps=4)
        held = held_frame()
        page.mouse.up(button='right')
    expect(stage).to_have_attribute('data-orbit', 'false', timeout=15000)
    expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
    assert canvas.evaluate('el=>el.width') == full_width
    # New distant tiles can arrive on release. At the same camera angle,
    # the already loaded foreground must retain its shape and lighting.
    from io import BytesIO
    from PIL import Image, ImageChops
    before = Image.open(BytesIO(held)).convert('RGB')
    after = Image.open(BytesIO(canvas.screenshot())).convert('RGB')
    w, h = before.size
    diff = ImageChops.difference(before, after).crop((w//4, 2*h//3, 3*w//4, h-10)).convert('L')
    assert sum(diff.histogram()[8:]) < diff.width * diff.height * .01, 'foreground changed on release'
    end = view(page)
    assert end['direction'][1] < .40 and abs(end['distance']-start['distance']) < .001
    expect(stage).to_have_attribute('data-level', '3')
    assert '2' in stage.get_attribute('data-levels').split(',')


def check_pyramid(page, share, root):
    """Exercise the real offline survey in Chrome, without a cloud account."""
    manifest = json.loads((root / 'manifest.json').read_text())
    stage = page.locator('#collaborative-map-stage')
    errors, downloaded, rejected = [], [], []
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.on('console', lambda msg: errors.append(msg.text) if 'Shader Error' in msg.text else None)
    blocked = set()

    def serve(route):
        key = route.request.url.split('/route-v1/')[-1]
        if key not in manifest or key in blocked:
            rejected.append(key)
            route.fulfill(status=404)
            return
        downloaded.append(key)
        route.fulfill(path=root / 'tiles/route-v1' / key,
                      content_type='image/webp' if key.endswith('.webp') else 'application/octet-stream')

    page.route('**/collaborative-tiles/route-v1/**', serve)
    touch_page = page
    browser = page.context.browser
    desktop = browser.new_page(has_touch=False)
    desktop.route('**/collaborative-tiles/route-v1/**', serve)
    desktop.on('pageerror', lambda error: errors.append(str(error)))
    desktop.on('console', lambda msg: errors.append(msg.text) if 'Shader Error' in msg.text else None)
    if '--lighting' in sys.argv:
        check_lighting(desktop, share)
        assert not errors and not rejected, (errors, rejected)
        return
    for page, width, height in [(desktop, 1360, 900), (touch_page, 390, 844)]:
        stage = page.locator('#collaborative-map-stage')
        downloaded.clear()
        page.set_viewport_size({'width': width, 'height': height})
        open_sandbox(page, share)
        expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
        expect(stage).to_have_attribute('data-level', '0')
        assert not downloaded, 'full overview should not request any route tiles'
        before = view(page)
        watch_resolution(stage)
        page.click('#collaborative-detail')
        expect(stage).to_have_attribute('data-level', '3', timeout=90000)
        # L3 at the focus can be drawn before its neighbours arrive.
        expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
        expect(page.locator('#collaborative-detail-status')).to_contain_text('影像约 50 米/像素 · 高程约 30 米/格')
        expect(page.locator('#collaborative-quality option[value="2"]')).to_contain_text('影像 50 米 / 高程 90 米')
        assert not errors, errors
        # At Hejiachong the mobile frustum can include the south-west tile
        # until the camera follows the finer DEM down to the valley floor.
        visible = {'3/132/98.webp', '3/132/97.webp', '3/131/97.webp'}
        if width == 1360:
            visible.update({'3/131/98.webp', '3/133/97.webp'})
        photos = {k for k in downloaded if k.endswith('.webp')}
        assert visible <= photos <= visible | {'3/131/98.webp'}, downloaded
        assert all(manifest[k]['width'] == 174 for k in photos), 'unexpected fine imagery resolution'
        assert {k[:-4] for k in downloaded if k.endswith('.bin')} == {k[:-5] for k in photos}, downloaded
        assert len(downloaded) == 2 * len(photos), 'duplicate transfer on first zoom'
        expect(stage).to_have_attribute('data-resident', str(len(visible)))
        print(f'{width}px: {len(downloaded)} tile responses, {len(visible)} resident tiles, '
              f'{sum(manifest[k]["bytes"] for k in downloaded):,} payload bytes to first fine view', flush=True)
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'route-{width}.png')
        check_resolution(stage)
        # A late neighbour may change coverage, but it must not simplify the
        # entire stationary view below even one complete fine tile.
        triangles = page.evaluate('window.detailFrames')
        with (root / 'tiles/route-v1/3/132/98.bin').open('rb') as dem:
            posts = int.from_bytes(dem.read(2), 'little')
        assert triangles and min(triangles) >= 2 * (posts - 1)**2, triangles
        check_low_angle(page, width == 390)
        check_resolution(stage)
        page.click('#collaborative-mode-model')
        expect(stage).to_have_attribute('data-mode', 'model')
        page.click('#collaborative-mode-cloud')
        page.click('#collaborative-detail')
        after = view(page)
        assert abs(before['distance'] - after['distance']) < .001
        expect(stage).to_have_attribute('data-level', '0', timeout=15000)
        expect(stage).to_have_attribute('data-resident', '0', timeout=15000)
        if width == 1360:
            check_snow_pan(desktop)
    desktop.close()
    assert not rejected, rejected
    # Reopen from the full overview, then reload to lose all in-memory caches.
    # The same centre must reach L3 without fetching its DEM again.
    previous = {key for key in downloaded if key.endswith('.bin')}
    assert any(key.startswith('3/') for key in previous)
    for reopen in (False, True):
        if reopen:
            open_sandbox(page, share)
            expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
        downloaded.clear()
        page.click('#collaborative-mode-model')
        expect(stage).to_have_attribute('data-mode', 'model')
        page.click('#collaborative-detail')
        expect(stage).to_have_attribute('data-level', '3', timeout=90000)
        expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
        assert not previous.intersection(downloaded), downloaded
        assert not any(k.endswith('.webp') for k in downloaded), downloaded
    print('Warm zoom and reload: no repeated elevation downloads', flush=True)
    stage.evaluate('''el => {
        window.levels = [];
        new MutationObserver(records => window.levels.push(...records.map(r=>r.oldValue)))
          .observe(el,{attributes:true,attributeOldValue:true,attributeFilter:['data-level']});
    }''')
    stage.scroll_into_view_if_needed()
    box = stage.bounding_box()
    x, y = box['x'] + box['width']*.18, box['y'] + box['height']*.75
    page.mouse.move(x, y)
    page.mouse.down()
    page.mouse.move(x + box['width']*.68, y, steps=4)
    expect(stage).to_have_attribute('data-settled', 'false')
    page.wait_for_function('''() => new Promise(resolve => {
        let frames = 12;
        function tick() { if (--frames) requestAnimationFrame(tick); else resolve(true); }
        requestAnimationFrame(tick);
    })''')
    assert not any(k.endswith('.webp') for k in downloaded), downloaded
    page.mouse.up()
    expect(stage).to_have_attribute('data-settled', 'true', timeout=60000)
    assert stage.get_attribute('data-level') in ('2', '3')
    assert not page.evaluate('window.levels.includes("0")'), 'station pan flashed the overview'
    page.close()
    # Use a fresh context: a warm disk cache would mask the missing L3 response.
    page = browser.new_page(has_touch=True, viewport={'width':390,'height':844})
    page.on('pageerror', lambda error: errors.append(str(error)))
    page.route('**/collaborative-tiles/route-v1/**', serve)
    stage = page.locator('#collaborative-map-stage')
    downloaded.clear()
    blocked.add('3/132/97.bin')
    open_sandbox(page, share)
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
    with page.expect_response(lambda r: r.url.endswith('/collaborative-tiles/route-v1/3/132/97.bin'),
                              timeout=60000) as failure:
        page.click('#collaborative-detail')
    assert failure.value.status == 404
    expect(stage).to_have_attribute('data-level', '3', timeout=60000)
    expect(stage).to_have_attribute('data-settled', 'true', timeout=60000)
    expect(stage).to_have_attribute('data-levels', '2,3')
    assert '2/66/48.webp' in downloaded and '3/132/98.webp' in downloaded
    page.click('#collaborative-mode-model')
    expect(stage).to_have_attribute('data-level', '3', timeout=30000)
    assert any(key.startswith('3/') and key.endswith('.bin') for key in rejected), rejected
    assert not errors, errors

    # A missing neighbour leaves the centre surrounded by coarser terrain.
    # Lowering the limit must restore the covered quadrant with valid lighting.
    page.close()
    blocked.clear()
    blocked.update(k for k in manifest if k.split('.')[0] not in ('2/66/49', '3/132/98'))
    page = browser.new_page(has_touch=True, reduced_motion='reduce', viewport={'width':390,'height':844})
    page.route('**/collaborative-tiles/route-v1/**', serve)
    open_sandbox(page, share)
    stage = page.locator('#collaborative-map-stage')
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
    page.click('#route-settings > summary')
    quality = page.locator('#collaborative-quality')
    quality.select_option('3')
    page.click('#collaborative-detail')
    expect(stage).to_have_attribute('data-level', '3', timeout=45000)
    expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
    page.evaluate('window.CollaborativeMap3D.zoomBy(.60 / window.CollaborativeMap3D.getView().distance)')
    expect(stage).to_have_attribute('data-levels', '0,2,3', timeout=45000)
    expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
    quality.select_option('2')
    expect(stage).to_have_attribute('data-level', '2', timeout=45000)
    expect(stage).to_have_attribute('data-settled', 'true', timeout=45000)
    from io import BytesIO
    from PIL import Image
    image = Image.open(BytesIO(stage.locator('canvas').screenshot())).convert('L')
    assert sum(image.histogram()[:10]) < image.width*image.height*.001, 'black patch after zooming out'


def check(password):
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=shutil.which('google-chrome'),
                                    args=['--enable-unsafe-swiftshader'])
        if '--live' in sys.argv:
            from browser_live import check_live
            check_live(browser, BASE, password)
            browser.close()
            return
        if '--chunks' in sys.argv:
            from browser_chunks import check_chunks
            check_chunks(browser, BASE, password)
            browser.close()
            return
        if '--exports' in sys.argv:
            from browser_exports import check_exports
            check_exports(browser, BASE, password)
            browser.close()
            return
        if '--staff' in sys.argv:
            from browser_staff import check_staff
            check_staff(browser, BASE, password)
            browser.close()
            return
        if '--upload' in sys.argv:
            from browser_collaborative_upload import check_upload
            check_upload(browser, BASE, password)
            browser.close()
            return
        if '--operations' in sys.argv:
            from browser_operations import check_operations
            check_operations(browser, BASE, password)
            browser.close()
            return
        high_dpi = '--lighting' in sys.argv or bool(os.getenv('COLLABORATIVE_TEST_ROUTE_DIR'))
        page = browser.new_context(has_touch=True, device_scale_factor=1.5 if high_dpi else 1).new_page()
        if '--editor' in sys.argv:
            from browser_editor import check_editor
            check_editor(page, BASE, password)
            browser.close()
            return
        if '--book' in sys.argv:
            from browser_book import check_book
            check_book(page, BASE, password)
            browser.close()
            return
        if '--projects' in sys.argv:
            from browser_projects import check_projects
            check_projects(page, BASE, password)
            browser.close()
            return
        if '--lighting' in sys.argv:
            if root := os.getenv('COLLABORATIVE_TEST_ROUTE_DIR'):
                check_pyramid(page, BASE + '/collaborative', Path(root))
            else:
                check_lighting(page, BASE + '/collaborative')
            browser.close()
            return
        page.goto(BASE + '/admin/login?next=/admin/collaborative')
        page.fill('#username', 'admin')
        page.fill('#password', password)
        page.click('form button')
        expect(page.locator('.period-tabs [aria-current]')).to_have_text('站点提交')
        page.get_by_role('link', name='提交到永坪').click()
        page.locator('#teacher-camp [name=auto_draft]').uncheck()
        page.fill('#teacher-camp textarea', '全营作品测试')
        page.click('#teacher-camp button[type=submit]')
        expect(page.locator('.collaborative-media-item')).to_contain_text('全营作品测试')
        page.goto(BASE + '/admin/collaborative/publish?campaign=1&station=10')
        page.fill('#d-title', '永坪成果')
        page.fill('#d-sum', '保留未保存的介绍')
        page.click('[name=add_asset_id]')
        expect(page.locator('[data-draft-row]')).to_be_visible()
        expect(page.locator('#d-sum')).to_have_value('保留未保存的介绍')
        page.click('[value=save_and_preview]')
        expect(page.locator('.collaborative-media-item')).to_contain_text('全营作品测试')
        page.click('text=返回继续编辑')
        page.once('dialog', lambda dialog: dialog.accept())
        page.click('[value=publish]')
        expect(page.locator('[value=withdraw]')).to_be_visible()
        page.goto(BASE + '/collaborative')
        share = page.url
        assert share.startswith(BASE + '/c/')
        check_course(page, share)
        if root := os.getenv('COLLABORATIVE_TEST_ROUTE_DIR'):
            check_pyramid(page, share, Path(root))
            browser.close()
            return
        check_map(page, share)
        for width, height in [(1360, 900), (390, 844)]:
            page.set_viewport_size({'width': width, 'height': height})
            page.goto(share + '/present?station=10')
            expect(page.locator('.collaborative-present-title')).to_have_text('永坪')
            page.click('[data-mode=finale]')
            page.click('#collaborative-slide-next')
            expect(page.locator('.collaborative-media-item')).to_be_visible()
            expect(page.locator('.collaborative-media-item')).to_contain_text('全营作品测试')
            if output := os.getenv('SMOKE_SCREENSHOTS'):
                page.screenshot(path=Path(output) / f'finale-{width}.png')
        browser.close()


with tempfile.TemporaryDirectory() as tmp:
    binary = Path(tmp) / 'camp'
    subprocess.run(['go', 'build', '-o', binary, './cmd/camp'], check=True)
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        ADDR = '127.0.0.1:' + str(sock.getsockname()[1])
    BASE = 'http://' + ADDR
    password = secrets.token_hex(16)
    server = subprocess.Popen([binary], cwd=tmp, env={
        'ADMIN_PASSWORD': password, 'PUBLIC_BASE_URL': BASE,
        'LISTEN_ADDR': ADDR, 'DATA_DIR': str(Path(tmp) / 'data'),
        'COLLABORATIVE_OSS_TILES': '1' if os.getenv('COLLABORATIVE_TEST_ROUTE_DIR') else '0',
        'COLLABORATIVE_ROUTE_TILES': '1' if os.getenv('COLLABORATIVE_TEST_ROUTE_DIR') else '0',
    })
    try:
        for _ in range(100):
            if server.poll() is not None:
                raise RuntimeError('Temporary server stopped')
            try:
                with urlopen(BASE + '/healthz', timeout=1):
                    break
            except URLError:
                time.sleep(0.1)
        else:
            raise RuntimeError('Temporary server not ready')
        check(password)
    finally:
        server.terminate()
        server.wait(timeout=35)
