"""Manual Chrome smoke test against an isolated, temporary HTTP instance."""
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import time
from urllib.error import URLError
from urllib.request import urlopen

from playwright.sync_api import expect, sync_playwright


BASE = 'http://127.0.0.1:18763'


def check_map(page, share):
    stage = page.locator('#hl-map-stage')
    # Returning visitors can have the old, unversioned modules cached for a day.
    page.route('**/hl-terrain.mjs', lambda route: route.fulfill(
        content_type='text/javascript', body='export const WORLD_W = 24;'))
    page.route('**/hl-detail.mjs', lambda route: route.abort())
    cloud = page.locator('#hl-mode-cloud')
    model = page.locator('#hl-mode-model')
    for width, height in [(1360, 900), (390, 844)]:
        page.set_viewport_size({'width': width, 'height': height})
        page.goto(share)
        expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
        expect(cloud).to_have_attribute('aria-pressed', 'true')
        model.click()
        expect(stage).to_have_attribute('data-mode', 'model')
        expect(model).to_have_attribute('aria-pressed', 'true')
        cloud.click()
        expect(stage).to_have_attribute('data-mode', 'cloud')
        slider = page.locator('#hl-relief')
        expect(slider).to_have_value('5')
        slider.press('Home')
        expect(stage).to_have_attribute('data-relief', '1')
        page.click('#hl-detail')
        expect(stage).to_have_attribute('data-detail', '1', timeout=20000)
        slider.press('End')
        expect(stage).to_have_attribute('data-relief', '11')
        model.click()
        expect(stage).to_have_attribute('data-mode', 'model')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'detail-{width}.png')
        page.click('#hl-zoom-reset')
        expect(stage).to_have_attribute('data-detail', 'overview')
        expect(slider).to_have_value('5')
        cloud.click()
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'map-{width}.png')
    normal = '**/hl-normal.webp*'
    satellite = '**/hl-satellite.webp*'
    page.route(normal, lambda route: route.abort())
    page.goto(share)
    expect(stage).to_have_attribute('data-normal', 'failed', timeout=20000)
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
    page.unroute(normal)
    page.route(satellite, lambda route: route.abort())
    page.goto(share)
    expect(stage).to_have_attribute('data-cloud', 'failed', timeout=20000)
    expect(stage).to_have_attribute('data-mode', 'model')
    page.unroute(satellite)
    page.click('#hl-texture-retry')
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=20000)
    page.set_viewport_size({'width': 1360, 'height': 900})
    page.route('**/hl-detail.mjs?*', lambda route: route.abort())
    page.goto(share)
    expect(page.locator('#hl-map-status')).to_contain_text('地图组件加载失败')
    page.click('[data-station-select="2"]')
    expect(page.locator('[data-station-panel="2"]')).to_be_visible()


def check(password):
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=shutil.which('google-chrome'),
                                    args=['--enable-unsafe-swiftshader'])
        page = browser.new_page()
        page.goto(BASE + '/admin/login?next=/admin/hl')
        page.fill('#password', password)
        page.click('form button')
        expect(page.locator('.hl-kpi-row')).to_be_visible()
        page.goto(BASE + '/admin/hl/upload')
        page.fill('#teacher-camp textarea', '全营作品测试')
        page.click('#teacher-camp button[type=submit]')
        expect(page.locator('.hl-media-item')).to_contain_text('全营作品测试')
        page.goto(BASE + '/admin/hl/publish?campaign=1&station=10')
        page.fill('#d-title', '永坪成果')
        page.fill('#d-sum', '保留未保存的介绍')
        page.click('[name=add_asset_id]')
        expect(page.locator('[data-draft-row]')).to_be_visible()
        expect(page.locator('#d-sum')).to_have_value('保留未保存的介绍')
        page.click('[value=save_and_preview]')
        expect(page.locator('.hl-media-item')).to_contain_text('全营作品测试')
        page.click('text=返回继续编辑')
        page.click('[value=publish]')
        expect(page.locator('[value=withdraw]')).to_be_visible()
        page.goto(BASE + '/honglian')
        share = page.url
        assert share.startswith(BASE + '/c/')
        check_map(page, share)
        for width, height in [(1360, 900), (390, 844)]:
            page.set_viewport_size({'width': width, 'height': height})
            page.goto(share + '/present?station=10')
            expect(page.locator('.hl-present-title')).to_have_text('永坪')
            expect(page.locator('.hl-media-item')).to_contain_text('全营作品测试')
            if output := os.getenv('SMOKE_SCREENSHOTS'):
                page.screenshot(path=Path(output) / f'finale-{width}.png')
        browser.close()


with tempfile.TemporaryDirectory() as tmp:
    binary = Path(tmp) / 'camp'
    subprocess.run(['go', 'build', '-o', binary, '.'], check=True)
    password = secrets.token_hex(16)
    server = subprocess.Popen([binary], cwd=tmp, env={
        'ADMIN_PASSWORD': password, 'PUBLIC_BASE_URL': BASE,
        'LISTEN_ADDR': '127.0.0.1:18763', 'DATA_DIR': str(Path(tmp) / 'data'),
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
