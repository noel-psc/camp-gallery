import io
import os
from pathlib import Path

from PIL import Image
from playwright.sync_api import expect

from browser_exhibit import fits, publish


def check_book(page, base, password):
    page.set_default_timeout(6000)
    page.goto(base + '/collaborative')
    share = page.url
    page.goto(share + '/book')
    expect(page.locator('article')).to_have_count(0)
    expect(page.locator('nav button')).to_have_count(0)
    page.goto(base + '/admin/login?next=/admin/collaborative')
    page.fill('#username', 'admin')
    page.fill('#password', password)
    page.click('form button')
    page.goto(base + '/admin/collaborative/stations')
    expect(page.locator('textarea[name=task_summary]').first).to_be_visible()
    pictures = []
    for width, height in [(180, 320), (640, 360)]:
        data = io.BytesIO()
        Image.new('RGB', (width, height), '#9b5448').save(data, format='PNG')
        pictures.append((f'{width}.png', 'image/png', data.getvalue()))
    publish(page, base, 5, pictures)
    publish(page, base, 6, pictures[:1])
    page.goto(base + '/admin/collaborative/upload')
    page.fill('#teacher-camp textarea', '全班的最后一站')
    page.click('#teacher-camp button[type=submit]')
    page.goto(base + '/admin/collaborative/publish?campaign=1&station=10')
    page.fill('#d-title', '我们的合影与回忆')
    page.click('[name=add_asset_id]')
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_be_visible()
    page.goto(share + '/book')
    expect(page.locator('article .heading strong')).to_have_text(['静宁 · 第6组', '六盘山 · 第5组', '永坪 · 全营共同终点'])
    expect(page.locator('main')).to_contain_text('全班的最后一站')
    expect(page.locator('nav button')).to_be_visible()
    assert page.locator('img').evaluate_all('(imgs) => imgs.length === 4 && imgs.every(i => i.naturalWidth > 0)')
    assert not page.locator('a[href^="/m/"],a[href^="/admin"],a[href^="/s/"]').count()
    for width in [390, 1280]:
        page.set_viewport_size({'width': width, 'height': 880})
        fits(page)
        assert page.locator('.heading b').evaluate_all('els => els.every(e => e.offsetHeight < 1.5 * parseFloat(getComputedStyle(e).fontSize))')
        if output := os.getenv('SMOKE_SCREENSHOTS'):
            page.screenshot(path=Path(output) / f'book-{width}.png')
    page.emulate_media(media='print')
    expect(page.locator('nav')).to_be_hidden()
    assert page.locator('article').first.evaluate('e => getComputedStyle(e).breakBefore') == 'page'
    assert page.locator('article').evaluate_all('''els => els.every(e => {
        const source = e.querySelector('.source');
        return source && source.offsetTop < e.querySelector('p, figure, h3').offsetTop;
    })''')
    page.pdf(format='A4', prefer_css_page_size=True, path=Path(output) / 'book.pdf' if output else None)
    page.emulate_media(media='screen')
    page.route('**/media/**', lambda route: route.abort())
    page.reload()
    expect(page.locator('figure').first).to_contain_text('图片暂未加载')
    expect(page.locator('nav button')).to_be_visible()
