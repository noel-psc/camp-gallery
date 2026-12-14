"""Exercise the public gallery and projector with synthetic media on a fresh local site."""
import io
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import tempfile
import time
from urllib.error import URLError
from urllib.request import urlopen
from zipfile import ZipFile

from PIL import Image
from playwright.sync_api import expect, sync_playwright


def fixtures(page):
    picture = io.BytesIO()
    Image.new('RGB', (300, 460), '#86533b').save(picture, format='PNG')
    document = io.BytesIO()
    with ZipFile(document, 'w') as doc:
        doc.writestr('[Content_Types].xml', '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>')
        doc.writestr('_rels/.rels', '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>')
        doc.writestr('word/document.xml', '<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>活动记录</w:t></w:r></w:p></w:body></w:document>')
    video = page.evaluate('''() => new Promise(resolve => {
        const canvas = document.createElement('canvas');
        const ctx = canvas.getContext('2d');
        const recorder = new MediaRecorder(canvas.captureStream(12), {mimeType:'video/webm'});
        recorder.ondataavailable = async e => resolve(Array.from(new Uint8Array(await e.data.arrayBuffer())));
        recorder.start();
        let frame = 0;
        const timer = setInterval(() => {
            ctx.fillRect(frame * 10, 30, 20, 20);
            if (++frame === 16) { clearInterval(timer); recorder.stop(); }
        }, 80);
    })''')
    return [('手绘路线.png', 'image/png', picture.getvalue()), ('研学记录.webm', 'video/webm', bytes(video)),
            ('活动记录.docx', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', document.getvalue())]


def publish(page, base, station, files):
    if files:
        page.goto(base + '/admin/collaborative/upload?campaign=1')
        form = page.locator('#teacher-group form')
        csrf = form.locator('[name=csrf]').input_value()
        group = form.locator(f'[data-group-no="{station}"]').get_attribute('value')
        for name, mime, data in files:
            response = page.request.post(base + '/admin/collaborative/upload?campaign=1&mode=group', multipart={
                'csrf': csrf, 'request_id': secrets.token_hex(16), 'group_id': group, 'auto_draft': '1',
                'files': {'name': name, 'mimeType': mime, 'buffer': data},
            }, max_redirects=0)
            assert response.status == 303, (name, response.status)
    page.goto(base + f'/admin/collaborative/publish?campaign=1&station={station}')
    expect(page.locator('[data-draft-row]')).to_have_count(len(files))
    page.fill('#d-title', '沿途见闻' * 24 if station == 6 else f'研学手记{station}')
    page.fill('#d-proc', '小组的制作记录。' * 120 if station == 6 else '研学活动记录。')
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_be_visible()


def fits(page):
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')


def capture(page, name):
    if output := os.getenv('SMOKE_SCREENSHOTS'):
        page.screenshot(path=Path(output) / f'exhibit-{name}.png')


def check_navigation(page, share):
    for width, height in [(360, 740), (390, 844), (430, 920), (844, 390)]:
        page.set_viewport_size({'width': width, 'height': height})
        page.goto(share + '/works')
        fits(page)
        expect(page.locator('.collaborative-exhibit-progress a')).to_have_count(9)
        nav = page.locator('.collaborative-public-links')
        expect(nav.locator('a')).to_have_text(['长征路线', '小组作品', '全营成果', '关于课程'])
        assert nav.evaluate('(e) => e.getBoundingClientRect().bottom === innerHeight && e.clientHeight < 65')
        page.locator('.collaborative-public-menu summary').click()
        expect(page.locator('.collaborative-public-menu').get_by_text('课堂投屏')).to_be_visible()
        page.keyboard.press('Escape')
        nav.get_by_text('全营成果').click()
        expect(page.locator('#works')).to_contain_text('全营成果正在整理')
        fits(page)
        nav.get_by_text('关于课程').click()
        expect(page.locator('article')).to_contain_text('全班分享码')
        expect(page.locator('article')).to_contain_text('个人码')
        fits(page)
        capture(page, width)


def check_map(page, share):
    page.set_viewport_size({'width': 844, 'height': 390})
    page.goto(share + '?station=10')
    expect(page.locator('#collaborative-map-stage')).to_have_attribute('data-mode', 'cloud', timeout=30000)
    page.locator('[aria-controls="collaborative-course"]').click(timeout=15000)
    expect(page.locator('[data-station-panel="10"]')).to_contain_text('全营成果正在整理')
    page.locator('.collaborative-order-btn').nth(4).click()
    expect(page.locator('[data-station-panel="6"]')).to_be_visible()
    expect(page.locator('.collaborative-map-node.is-active')).to_contain_text('静宁')
    page.click('[aria-controls="collaborative-sandbox"]')
    expect(page.locator('#collaborative-map-stage canvas')).to_be_visible(timeout=15000)
    fits(page)


def check_gallery(page, share, doc):
    page.set_viewport_size({'width': 390, 'height': 844})
    page.goto(share + '/works')
    expect(page.locator('.collaborative-work-card')).to_have_count(2)
    expect(page.locator('.collaborative-exhibit-progress li')).to_have_count(7)
    capture(page, 'gallery')
    filters = page.locator('.collaborative-exhibit-filter')
    expect(filters.locator('form')).to_be_hidden()
    filters.locator('summary').click()
    filters.locator('[name=station]').select_option('6')
    filters.locator('[name=group]').select_option('6')
    filters.locator('[name=kind]').select_option('video')
    filters.locator('button').click()
    expect(page.locator('.collaborative-work-card')).to_have_count(1)
    expect(page.locator('.collaborative-work-card')).to_contain_text('静宁')
    page.locator('.collaborative-work-thumb').click()
    expect(page.locator('#collaborative-lightbox-img')).to_be_visible()
    page.keyboard.press('Escape')
    page.locator('.collaborative-work-card .collaborative-link').scroll_into_view_if_needed()
    before = page.evaluate('scrollY')
    assert before > 0
    page.locator('.collaborative-work-card .collaborative-link').click()
    expect(page.locator('#works video')).to_have_js_property('paused', True)
    with page.expect_download() as download:
        page.get_by_text('下载 DOCX').click()
    assert download.value.path().read_bytes() == doc
    page.go_back()
    expect(page.locator('[name=kind]')).to_have_value('video')
    page.wait_for_function('y => Math.abs(scrollY - y) <= 2', arg=before)
    fits(page)
    page.set_viewport_size({'width': 1200, 'height': 800})
    expect(filters.locator('form')).to_be_visible()
    expect(page.locator('.collaborative-public-tools').get_by_text('课堂投屏')).to_be_visible()
    expect(page.locator('.collaborative-public-tools').get_by_text('班级纪念册')).to_be_visible()
    fits(page)


def check_group_projector(page, base):
    page.goto(base + '/admin/projects?kind=collaborative')
    form = page.locator('#project-form')
    form.locator('[name=title]').fill('植物观察')
    form.locator('summary').click()
    form.locator('[name=course]').select_option('groups')
    form.locator('[name=groups]').fill('2')
    form.locator('[name=no_finale]').check()
    form.locator('button').click()
    form = page.locator('#session-form')
    form.locator('[name=school]').fill('示例小学')
    form.locator('[name=held_on]').fill('2027-04-01')
    form.locator('[name=capacity]').fill('24')
    form.locator('[name=deadline]').fill('2099-04-01T12:00')
    form.locator('button').click()
    page.get_by_text('进入本期工作台', exact=True).click()
    share = base + page.get_by_text('本期公开页', exact=True).get_attribute('href')
    page.get_by_text('小组进度', exact=True).click()
    page.get_by_text('编辑与发布', exact=True).last.click()
    page.fill('#d-title', '第二组的标本')
    page.fill('#d-sum', '两片叶子')
    page.fill('#d-proc', '观察叶脉')
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_be_visible()
    page.set_viewport_size({'width': 360, 'height': 740})
    page.goto(share)
    expect(page.locator('.collaborative-public-links a')).to_have_text(['小组作品', '关于课程'])
    fits(page)
    page.get_by_text('查看完整成果').click()
    page.locator('.collaborative-public-menu summary').click()
    page.locator('.collaborative-public-menu').get_by_text('课堂投屏').click()
    expect(page.locator('[data-slide]:visible')).to_have_text('两片叶子')
    expect(page.locator('[data-mode]')).to_have_text(['小组汇报'])
    fits(page)
    page.keyboard.press('PageDown')
    expect(page.locator('[data-slide]:visible')).to_contain_text('观察叶脉')
    page.keyboard.press('ArrowUp')
    expect(page.locator('main')).to_contain_text('本组成果正在整理')
    page.keyboard.press('ArrowDown')
    expect(page.locator('[data-slide]:visible')).to_have_text('两片叶子')
    page.get_by_text('退出投屏', exact=True).click()
    expect(page.locator('#works')).to_contain_text('第二组的标本')


def check_projector(page, share):
    page.set_viewport_size({'width': 1024, 'height': 768})
    media = []
    page.on('request', lambda r: media.append(r.resource_type) if r.resource_type == 'media' else None)
    page.goto(share + '/present?station=4')
    expect(page.locator('#collaborative-present-history')).to_contain_text('本组成果正在整理')
    assert page.locator('#collaborative-present-history').bounding_box()['width'] > 850
    page.keyboard.press('f')
    page.wait_for_function('!!document.fullscreenElement')
    page.keyboard.press('PageDown')
    expect(page.locator('h1')).to_have_text('静宁')
    assert page.evaluate('!!document.fullscreenElement')
    page.get_by_text('小组汇报', exact=True).click()
    expect(page.locator('[data-slide]:visible')).to_have_count(1)
    fits(page)
    capture(page, 'report')
    page.locator('.collaborative-media-item img').click()
    expect(page.locator('#collaborative-lightbox')).to_be_visible()
    page.keyboard.press('PageDown')
    expect(page.locator('#collaborative-lightbox')).to_be_hidden()
    assert not media, 'video fetched before it was played'
    page.keyboard.press('ArrowRight')
    video = page.locator('video')
    expect(video).to_be_visible()
    video.evaluate('v => v.play()')
    expect(video).to_have_js_property('paused', False)
    page.keyboard.press('PageDown')
    expect(video).to_have_js_property('paused', True)
    expect(page.get_by_text('下载 DOCX')).to_be_visible()
    page.emulate_media(reduced_motion='reduce')
    page.keyboard.press('PageDown')
    expect(page.locator('[data-slide]:visible')).to_contain_text('小组的制作记录')
    fits(page)
    page.keyboard.press('ArrowDown')
    expect(page.locator('h1')).to_have_text('六盘山')
    page.keyboard.press('f')
    page.wait_for_function('!document.fullscreenElement')
    page.set_viewport_size({'width': 1280, 'height': 720})
    page.get_by_text('全营总结').click()
    expect(page.locator('h1')).to_have_text('永坪')
    expect(page.locator('main')).to_contain_text('全营成果正在整理')
    expect(page.locator('a[href^="/admin"], a[href^="/m/"]')).to_have_count(0)
    fits(page)
    capture(page, 'finale')


def check(base, password):
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=shutil.which('google-chrome'), args=['--enable-unsafe-swiftshader'])
        page = browser.new_page(has_touch=True)
        page.set_default_timeout(6000)
        errors = []
        page.on('pageerror', lambda e: errors.append(e.message))
        page.goto(base + '/collaborative', wait_until='domcontentloaded')
        share = page.url
        check_navigation(page, share)
        page.goto(base + '/admin/login?next=/admin/collaborative')
        page.fill('#username', 'admin')
        page.fill('#password', password)
        page.click('form button')
        files = fixtures(page)
        publish(page, base, 1, [])
        publish(page, base, 6, files)
        check_gallery(page, share, files[-1][2])
        check_projector(page, share)
        publish(page, base, 10, [])
        page.goto(share + '/present?station=10')
        expect(page.locator('#collaborative-present-report')).to_contain_text('共同收尾说明')
        page.get_by_text('历史讲解').click()
        expect(page.locator('#collaborative-present-history')).to_be_visible()
        page.get_by_text('全营总结').click()
        expect(page.locator('#collaborative-present-report')).to_be_visible()
        for station in (6, 10):
            page.goto(base + f'/admin/collaborative/publish?campaign=1&station={station}')
            page.once('dialog', lambda dialog: dialog.accept())
            page.click('[value=withdraw]')
            page.goto(share + '/works')
            expect(page.locator('.collaborative-work-card')).to_have_count(1)
        expect(page.locator('main')).to_contain_text('全营成果正在整理')
        check_map(page, share)
        check_group_projector(page, base)
        assert not errors, errors
        browser.close()


if __name__ == '__main__':
    with tempfile.TemporaryDirectory() as tmp:
        binary = Path(tmp) / 'camp'
        subprocess.run(['go', 'build', '-o', binary, './cmd/camp'], check=True)
        password = secrets.token_hex(16)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            addr = '127.0.0.1:' + str(sock.getsockname()[1])
        base = 'http://' + addr
        server = subprocess.Popen([binary], cwd=tmp, env={
            'ADMIN_PASSWORD': password, 'PUBLIC_BASE_URL': base, 'LISTEN_ADDR': addr,
            'DATA_DIR': str(Path(tmp) / 'data'), 'COLLABORATIVE_OSS_TILES': '0', 'COLLABORATIVE_ROUTE_TILES': '0',
        })
        try:
            for _ in range(100):
                if server.poll() is not None:
                    raise RuntimeError('Temporary server stopped')
                try:
                    with urlopen(base + '/healthz', timeout=1):
                        break
                except URLError:
                    time.sleep(0.1)
            else:
                raise RuntimeError('Temporary server not ready')
            check(base, password)
        finally:
            server.terminate()
            server.wait(timeout=35)
