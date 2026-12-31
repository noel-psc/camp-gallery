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

from teacher_nav import period_nav, project_row, sidebar


THEME = '追寻长征烽火迹，AI激扬少年志'
BACKGROUND = f'“{THEME}”以红二十五军等红色长征足迹为主线，结合四年级学生认知特点，用 10 个代表性节点串联起历史故事与线下科创挑战。'
# Stable station link -> (route order and assigned group, place).
STOPS = {4: (4, '两当'), 6: (5, '静宁'), 5: (6, '六盘山'), 7: (7, '四坡村')}


def picture(name, size, color):
    data = io.BytesIO()
    Image.new('RGB', size, color).save(data, format='PNG')
    return name, 'image/png', data.getvalue()


def fixtures(page):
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
    return [picture('手绘路线.png', (300, 460), '#86533b'), ('研学记录.webm', 'video/webm', bytes(video)),
            ('活动记录.docx', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', document.getvalue())]


def publish(page, base, station, files):
    if files:
        page.goto(base + '/admin/collaborative/upload?campaign=1#teacher-group')
        form = page.locator('#teacher-group form')
        csrf = form.locator('[name=csrf]').input_value()
        number, place = STOPS[station]
        target = form.locator(f'[data-group-no="{number}"]')
        expect(target).to_have_text(f'第{number}站 {place} · 第{number}组')
        group = target.get_attribute('value')
        for name, mime, data in files:
            response = page.request.post(base + '/admin/collaborative/upload?campaign=1&mode=group', multipart={
                'csrf': csrf, 'request_id': secrets.token_hex(16), 'group_id': group, 'auto_draft': '1',
                'files': {'name': name, 'mimeType': mime, 'buffer': data},
            }, max_redirects=0)
            assert response.status == 303, (name, response.status)
        page.goto(base + f'/admin/collaborative/inbox?campaign=1&group={group}&station={station}')
        items = page.locator('.collaborative-media-item')
        expect(items).to_have_count(len(files))
        for name, _, _ in files:
            item = items.filter(has_text=name)
            expect(item.locator('.editor-detail')).to_contain_text(f'第{number}站 {place} · 第{number}组')
    page.goto(base + f'/admin/collaborative/publish?campaign=1&station={station}')
    rows = page.locator('[data-draft-row]')
    expect(rows).to_have_count(len(files))
    if files:
        chosen = page.locator('.editor-switch option:checked')
        expect(chosen).to_contain_text(f'第{number}站 {place}')
        expect(chosen).to_contain_text(f'第{number}组')
        for index, (name, _, _) in enumerate(files):
            expect(rows.nth(index)).to_contain_text(name)
    page.fill('#d-title', '沿途见闻' * 24 if station == 6 else f'研学手记{number if files else station}')
    page.fill('#d-proc', '小组的制作记录。' * 120 if station == 6 else '研学活动记录。')
    page.once('dialog', lambda dialog: dialog.accept())
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_be_visible()


def fits(page):
    assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')


def capture(page, name):
    if output := os.getenv('SMOKE_SCREENSHOTS'):
        page.screenshot(path=Path(output) / f'exhibit-{name}.png', timeout=30000)


def check_header(page):
    fits(page)
    expect(page.locator('.collaborative-brand-text strong')).to_have_text(THEME)
    expect(page.locator('.collaborative-brand-text small')).to_have_text('十站红色足迹 · 九组科创共创')
    expect(page.locator('.collaborative-hero h1')).to_have_text(THEME)
    expect(page.locator('.collaborative-footer span').first).to_have_text(THEME)
    # Full text in the DOM alone does not catch an ellipsis or an overlaid menu.
    visible = page.locator('.collaborative-brand-text strong, .collaborative-hero h1, '
                           '.collaborative-public-links a, .collaborative-public-tools:visible a, '
                           '.collaborative-public-menu:visible summary')
    assert visible.evaluate_all('''els => els.every(el => {
        const r = el.getBoundingClientRect();
        return el.scrollWidth <= el.clientWidth + 1 &&
            (getComputedStyle(el).overflowY === 'visible' || el.scrollHeight <= el.clientHeight + 1) &&
            r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= innerHeight &&
            [r.left + 2, r.right - 2].every(x => el.contains(document.elementFromPoint(x, r.y + r.height / 2)));
    })'''), 'title or navigation clipped or covered'


def check_theme_and_stations(page, share):
    """Read-only checks for a historical session's public /c/… URL."""
    for width, height in [(1360, 900), (390, 844)]:
        page.set_viewport_size({'width': width, 'height': height})
        page.goto(share)
        expect(page).to_have_title(f'{THEME} · 长征路线')
        check_header(page)
        expect(page.locator('.course-intro')).to_be_in_viewport()
        expect(page.locator('.route-heading .collaborative-hero-meta')).to_contain_text('9 组')
        expect(page.locator('.route-heading .collaborative-hero-meta')).to_contain_text('10 站')
        stage = page.locator('#collaborative-map-stage')
        assert THEME in stage.get_attribute('aria-label')
        expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
        capture(page, f'home-{width}')

        stage.evaluate('el => el.scrollIntoView({block:"center", behavior:"instant"})', timeout=30000)
        pins = stage.locator('.collaborative-3d-label[data-station-no="6"], .collaborative-3d-label[data-station-no="5"]')
        assert pins.evaluate_all('''els => els.every(el => {
            const r = el.getBoundingClientRect();
            return [r.left + 5, r.right - 5].every(x => el.contains(document.elementFromPoint(x, r.y + r.height / 2)));
        })'''), 'map labels clipped or overlapping'
        for station in (6, 5):
            number, name = STOPS[station]
            label = stage.locator(f'.collaborative-3d-label[data-station-no="{station}"]')
            expect(label.locator('span')).to_have_text([f'{number:02d}', f'{name}({number}组)'])
            expect(label).to_have_accessible_name(f'第{number}站 {name}，第{number}组')
            label.click(timeout=30000)
            expect(stage).to_have_attribute('data-moving', 'false', timeout=30000)
            panel = page.locator(f'[data-station-panel="{station}"]')
            expect(panel).to_be_visible()
            expect(panel.locator('h2')).to_have_text(name)
            expect(panel.locator('.collaborative-badge')).to_contain_text(f'第{number}组')
            expect(panel.locator('a')).to_have_js_property('href', f'{share}/station/{station}', timeout=30000)
            if station == 6 and os.getenv('SMOKE_SCREENSHOTS'):
                # Frame the pair for the handoff, without changing the selected stop.
                page.evaluate('''() => {
                    const map = window.CollaborativeMap3D;
                    map.zoomBy(4 / map.getView().distance);
                }''')
                if not stage.get_attribute('data-route-index'):
                    expect(stage).to_have_attribute('data-detail', '6', timeout=30000)
                    expect(stage).to_have_attribute('data-imagery', 'ready', timeout=30000)
                capture(page, f'stations-05-06-{width}')
        page.locator('.collaborative-public-links').get_by_text('关于课程').click(timeout=30000)
        expect(page).to_have_title(f'关于课程 · {THEME}')
        check_header(page)
        background = page.locator('article section').filter(has_text='课程背景')
        expect(background.locator('h2')).to_have_text('课程背景')
        assert background.locator('.collaborative-prose').inner_text().splitlines()[0] == BACKGROUND
        background.evaluate('el => el.scrollIntoView({block:"center", behavior:"instant"})')
        capture(page, f'background-{width}')

        page.goto(share + '/station/4')
        expect(page.locator('h1')).to_have_text('两当')
        for direction, stations in [('下一站', (6, 5, 7)), ('上一站', (5, 6, 4))]:
            for station in stations:
                number, name = STOPS[station]
                page.get_by_role('link', name=f'{direction}：{name}').click()
                expect(page.locator('h1')).to_have_text(name)
                assert page.url == f'{share}/station/{station}'
                expect(page).to_have_title(f'第{number}站 {name} · {THEME}')
                meta = page.locator('.collaborative-meta-strip')
                expect(meta).to_contain_text(f'路线第{number}站')
                expect(meta).to_contain_text(f'第{number}组负责')
                expect(page.locator('#works')).to_contain_text('本组成果正在整理')
                if station in (5, 6):
                    expect(page.locator('.collaborative-task-box')).to_contain_text(f'第{number}组')
                fits(page)


def check_student_tasks(page, base):
    roster = base + '/admin/collaborative/students?campaign=1'
    page.goto(roster)
    page.get_by_text('导入名单', exact=True).click()
    page.fill('#collaborative-roster-text', '测试班\t005\t小禾\t5\n测试班\t006\t小星\t6')
    page.get_by_role('button', name='预览名单').click()
    page.get_by_role('button', name='确认导入名单').click()
    expect(page.locator('.state-tabs, a[href^="/m/"], .downloads, a[href*="/upload?"]')).to_have_count(0)
    for station, student in [(6, '小禾'), (5, '小星')]:
        number, name = STOPS[station]
        row = page.locator('.students-table tbody tr').filter(has_text=student)
        expect(row).to_contain_text(f'第{number}组 · 第{number}站 {name}')
        expect(row).not_to_contain_text('未交')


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
        expect(page.locator('article')).not_to_contain_text('个人码')
        expect(page.locator('a[href^="/admin"], a[href^="/m/"]')).to_have_count(0)
        check_header(page)
        capture(page, width)


def check_map(page, share):
    page.set_viewport_size({'width': 320, 'height': 680})
    page.goto(share + '?station=10')
    stage = page.locator('#collaborative-map-stage')
    expect(stage).to_have_attribute('data-mode', 'cloud', timeout=30000)
    labels = stage.locator('.collaborative-3d-label:visible')
    expect(labels).to_have_count(10)
    assert labels.evaluate_all('''items => {
        const boxes = items.map(el => el.getBoundingClientRect());
        return boxes.every((a,i) => boxes.slice(i+1).every(b =>
            a.right <= b.left || b.right <= a.left || a.bottom <= b.top || b.bottom <= a.top));
    }'''), 'overlapping station labels on narrow phones'
    fits(page)
    settings = page.locator('#route-settings')
    settings.locator('summary').click()
    for width in (320, 390, 1360):
        page.set_viewport_size({'width': width, 'height': 844})
        settings.evaluate('el => el.scrollIntoView({block:"center", behavior:"instant"})')
        assert settings.evaluate('''el => {
            const slider = el.querySelector('input[type=range]').getBoundingClientRect();
            return [...el.querySelectorAll('button')].every(button => {
                const rect = button.getBoundingClientRect(), css = getComputedStyle(button);
                return rect.bottom < slider.top && rect.width >= 44 && rect.height >= 44 &&
                    button.scrollWidth <= button.clientWidth + 1 && css.borderTopStyle === 'solid' &&
                    css.borderTopColor !== 'rgba(0, 0, 0, 0)' &&
                    css.borderTopColor !== getComputedStyle(document.body).backgroundColor &&
                    button.contains(document.elementFromPoint(rect.x + rect.width/2, rect.y + rect.height/2));
            });
        }'''), 'camera controls need visible edges and usable targets above the slider'
        fits(page)
    settings.locator('summary').click()
    page.set_viewport_size({'width': 844, 'height': 390})
    page.locator('[aria-controls="collaborative-course"]').click(timeout=15000)
    expect(page.locator('[data-station-panel="10"]')).to_contain_text('全营成果正在整理')
    for station in (6, 5):
        number, name = STOPS[station]
        page.locator('.collaborative-order-btn').nth(number - 1).click()
        expect(page.locator(f'[data-station-panel="{station}"]')).to_be_visible()
        node = page.locator('.collaborative-map-node.is-active')
        expect(node).to_have_attribute('data-station-no', str(station))
        expect(node.locator('.collaborative-map-node-name')).to_have_text(name)
        expect(node.locator('.collaborative-map-node-num')).to_have_text(str(number))
        expect(node.locator('.route-pin-group')).to_have_text(f'第{number}组')
    page.click('[aria-controls="collaborative-sandbox"]')
    expect(page.locator('#collaborative-map-stage canvas')).to_be_visible(timeout=15000)
    fits(page)


def check_gallery(page, share, doc):
    page.set_viewport_size({'width': 390, 'height': 844})
    page.goto(share + '/works')
    expect(page).to_have_title(f'小组作品 · {THEME}')
    cards = page.locator('.collaborative-work-card')
    expect(cards.locator('.collaborative-meta')).to_have_text(['第1组 · 何家冲', '第5组 · 静宁', '第6组 · 六盘山'])
    expect(page.locator('.collaborative-exhibit-progress li')).to_have_count(6)
    capture(page, 'gallery')
    filters = page.locator('.collaborative-exhibit-filter')
    for station, kind in [(5, 'image'), (6, 'video')]:
        number, name = STOPS[station]
        expect(filters.locator('form')).to_be_hidden()
        filters.locator('summary').click()
        filters.locator('[name=station]').select_option(str(station))
        filters.locator('[name=group]').select_option(str(number))
        filters.locator('[name=kind]').select_option(kind)
        filters.locator('button').click()
        expect(cards).to_have_count(1)
        expect(cards.locator('.collaborative-meta')).to_have_text(f'第{number}组 · {name}')
        assert cards.locator('.collaborative-link').evaluate('a => a.href') == f'{share}/station/{station}#works'
    page.locator('.collaborative-work-thumb').click()
    expect(page.locator('#collaborative-lightbox-img')).to_be_visible()
    page.keyboard.press('Escape')
    page.set_viewport_size({'width': 390, 'height': 480})
    title = cards.get_by_role('link', name='沿途见闻' * 24, exact=True)
    title.focus()
    title.evaluate('a => a.scrollIntoView({block:"center", behavior:"instant"})')
    before = page.evaluate('scrollY')
    assert before > 0
    title.press('Enter')
    expect(page.locator('#works h2')).to_have_text('沿途见闻' * 24)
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
    page.goto(share + '/works?station=6&group=6')
    expect(cards).to_have_count(0)
    expect(page.locator('main')).to_contain_text('没有符合条件的公开作品')


def check_route_fallback(browser, share):
    native = browser.new_page(java_script_enabled=False)
    for station, name in [(6, '静宁'), (5, '六盘山')]:
        native.goto(share)
        native.locator(f'#route-pins a[href$="/station/{station}"]').click()
        expect(native.locator('main h1')).to_have_text(name)
    native.close()
    page = browser.new_page(reduced_motion='reduce', viewport={'width': 390, 'height': 844})
    page.route('**/collaborative-map-three.mjs*', lambda route: route.abort())
    page.goto(share)
    expect(page.locator('#collaborative-course')).to_be_visible()
    expect(page.get_by_role('link', name='重试沙盘')).to_be_visible()
    pin = page.locator('#route-pins [data-station-no="5"]')
    pin.press('Enter')
    expect(pin).to_have_attribute('aria-pressed', 'true')
    expect(page.locator('[data-station-panel="5"] h2')).to_have_text('六盘山')
    retry = page.get_by_role('link', name='重试沙盘')
    assert retry.evaluate('link => link.href') == share + '?station=5'
    fits(page)
    # The two-dimensional map remains available even if the 3D module never loaded.
    dem = '**/map-dem.bin*'
    page.route(dem, lambda route: route.abort())
    page.get_by_role('button', name='分层设色').click()
    flat = page.locator('#collaborative-elevation')
    expect(flat.get_by_role('button', name='重新加载')).to_be_visible()
    page.unroute(dem)
    flat.get_by_role('button', name='重新加载').click()
    expect(flat.locator('canvas')).to_have_attribute('data-settled', 'true')
    expect(page.locator('[data-station-panel="5"] h2')).to_have_text('六盘山')
    expect(page.locator('#route-feedback')).to_be_hidden()
    fits(page)
    page.close()


def check_teaching_route(page, base, share):
    page.goto(base + '/admin/projects')
    row = project_row(page, THEME)
    expect(row.get_by_role('link', name='作品', exact=True)).to_have_attribute('href', '/admin/collaborative/inbox?campaign=1')
    expect(row.get_by_role('link', name='进入管理')).to_have_attribute('href', '/admin/collaborative/inbox?campaign=1&view=stations')
    row.get_by_role('link', name='公开页 / 投屏', exact=True).click()
    course = base + '/admin/sessions/collaborative/1'
    page.wait_for_url(course)
    expect(page.locator('main h1')).to_have_text(THEME)
    expect(page.locator('.course-intro')).to_contain_text('何家冲')
    expect(page.locator('.students-table, .period-tabs, #session-form, a[href^="/m/"]')).to_have_count(0)
    expect(page.locator('[data-station-panel]')).to_have_count(10)
    expect(page.locator('#collaborative-map-stage')).to_have_attribute('data-mode', 'cloud', timeout=30000)
    nav = page.locator('.collaborative-public-links')
    for width, height in [(1360, 900), (390, 844)]:
        page.set_viewport_size({'width': width, 'height': height})
        fits(page)
        expect(page.locator('.course-manage')).to_be_visible()
        tools = page.locator('.collaborative-public-tools')
        expect(tools.get_by_text('班级纪念册')).to_be_visible()
        expect(tools.get_by_text('课堂投屏')).to_be_visible()
        expect(tools.get_by_text('课堂投屏')).to_have_js_property('href', share + '/present', timeout=30000)
        assert page.locator('.course-nav a, .collaborative-public-links a, .collaborative-public-tools a').evaluate_all('''items => items.every(el => {
            const r = el.getBoundingClientRect();
            return r.height >= 44 && r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= innerHeight &&
                el.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
        })'''), 'course navigation clipped or obscured'
        capture(page, f'class-{width}')
    page.locator('.collaborative-order-btn[data-station-no="6"]').click()
    page.get_by_role('link', name='查看静宁的课堂任务').click()
    page.wait_for_url(course + '/station/6#task')
    expect(page.locator('#task')).to_be_in_viewport()
    expect(page.locator('#task')).to_contain_text('第5组')
    expect(page.get_by_role('link', name='提交本站作品')).to_have_attribute('href', '/admin/collaborative/upload?campaign=1&group=5#teacher-group')
    page.go_back()
    page.locator('.route-list summary').click(timeout=30000)
    page.locator('.collaborative-station-row-link').filter(has_text='静宁').click(timeout=30000)
    page.wait_for_url(course + '/station/6')
    expect(page.locator('#task')).to_contain_text('第5组')
    expect(page.locator('main')).to_contain_text('渡过渭河')
    capture(page, 'class-jingning')
    page.locator('a[rel=next]').click()
    page.wait_for_url(course + '/station/5')
    expect(page.locator('#task')).to_contain_text('第6组')
    page.go_back()
    page.reload()
    expect(page.locator('h1')).to_have_text('静宁')
    nav.get_by_text('关于课程').click()
    expect(page.locator('#background')).to_contain_text(THEME)
    nav.get_by_text('小组作品').click()
    page.wait_for_url(course + '/works')
    expect(page.locator('.collaborative-work-card')).to_have_count(3)
    capture(page, 'class-works')
    nav.get_by_text('全营成果').click()
    page.wait_for_url(course + '/station/10')
    page.locator('.course-manage').click()
    page.wait_for_url(base + '/admin/collaborative/inbox?campaign=1&view=stations')
    expect(page.locator('[data-live-received]')).to_have_text('2')
    expect(page.locator('[data-live-groups]')).to_have_text('3 / 9 组已发布')
    expect(period_nav(page).locator('[aria-current]')).to_have_text('站点提交')
    sidebar(page).get_by_role('link', name='公开页 / 投屏', exact=True).click()
    page.wait_for_url(course)
    expect(page.locator('.course-intro')).to_be_in_viewport()


def check_group_projector(page, base):
    page.goto(base + '/admin/projects?new=project&kind=collaborative')
    form = page.locator('#project-form')
    form.locator('[name=title]').fill('植物观察')
    form.locator('summary').click()
    form.locator('[name=course]').select_option('groups')
    form.locator('[name=groups]').fill('2')
    form.locator('[name=no_finale]').check()
    form.locator('button').click()
    page.get_by_role('link', name='开设新一期').click()
    form = page.locator('#session-form')
    form.locator('[name=school]').fill('示例小学')
    form.locator('[name=held_on]').fill('2027-04-01')
    form.locator('[name=capacity]').fill('24')
    form.locator('[name=deadline]').fill('2099-04-01T12:00')
    form.locator('button').click()
    period_nav(page).get_by_role('link', name='展示', exact=True).click()
    share = base + page.get_by_text('公开页', exact=True).get_attribute('href')
    page.locator('.editor-switch select').select_option(index=1)
    page.locator('.editor-switch button').click()
    page.fill('#d-title', '第二组的标本')
    page.fill('#d-sum', '两片叶子')
    page.fill('#d-proc', '观察叶脉')
    page.once('dialog', lambda dialog: dialog.accept())
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_be_visible()
    page.set_viewport_size({'width': 360, 'height': 740})
    page.goto(share)
    expect(page.locator('.collaborative-public-links a')).to_have_text(['小组作品', '关于课程'])
    fits(page)
    page.get_by_role('link', name='第二组的标本', exact=True).click()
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
    page.route('**/present?station=6', lambda route: route.abort(), times=1)
    page.keyboard.press('PageDown')
    expect(page.get_by_role('button', name='重试')).to_be_visible()
    expect(page.locator('h1')).to_have_text('两当')
    assert page.evaluate('!!document.fullscreenElement')
    page.get_by_role('button', name='重试').click()
    expect(page.locator('h1')).to_have_text('静宁')
    expect(page).to_have_title(f'课堂展示 · 静宁 · {THEME}')
    expect(page.locator('.collaborative-present-heading > span')).to_have_text('路线第5站 · 第5组')
    assert page.url == share + '/present?station=6'
    assert page.evaluate('!!document.fullscreenElement')
    page.get_by_text('小组汇报', exact=True).click()
    expect(page.locator('[data-slide]:visible')).to_have_count(1)
    expect(page.locator('[data-slide]:visible h3')).to_have_text('手绘路线.png')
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
    expect(page).to_have_title(f'课堂展示 · 六盘山 · {THEME}')
    expect(page.locator('.collaborative-present-heading > span')).to_have_text('路线第6站 · 第6组')
    expect(page.locator('[data-slide]:visible h3')).to_have_text('山路记录.png')
    assert page.url == share + '/present?station=5'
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
        check_theme_and_stations(page, share)
        check_navigation(page, share)
        page.goto(base + '/admin/login?next=/admin/collaborative')
        page.fill('#username', 'admin')
        page.fill('#password', password)
        page.click('form button')
        check_student_tasks(page, base)
        files = fixtures(page)
        publish(page, base, 1, [])
        publish(page, base, 6, files)
        publish(page, base, 5, [picture('山路记录.png', (440, 200), '#46674e')])
        check_teaching_route(page, base, share)
        check_gallery(page, share, files[-1][2])
        check_projector(page, share)
        publish(page, base, 10, [])
        page.goto(share + '/present?station=10')
        expect(page.locator('#collaborative-present-report')).to_contain_text('共同收尾说明')
        page.get_by_text('历史讲解').click()
        expect(page.locator('#collaborative-present-history')).to_be_visible()
        page.get_by_text('全营总结').click()
        expect(page.locator('#collaborative-present-report')).to_be_visible()
        for station, remaining in [(6, 2), (5, 1), (10, 1)]:
            page.goto(base + f'/admin/collaborative/publish?campaign=1&station={station}')
            page.once('dialog', lambda dialog: dialog.accept())
            page.click('[value=withdraw]')
            expect(page.locator('.collaborative-flash-success')).to_contain_text('已撤回')
            page.goto(share + '/works')
            expect(page.locator('.collaborative-work-card')).to_have_count(remaining)
        expect(page.locator('main')).to_contain_text('全营成果正在整理')
        check_map(page, share)
        check_route_fallback(browser, share)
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
