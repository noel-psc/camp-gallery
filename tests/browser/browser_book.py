import os
from pathlib import Path

from playwright.sync_api import expect

from browser_exhibit import THEME, fits, picture, publish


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
    publish(page, base, 6, [picture('静宁手绘.png', (180, 320), '#9b5448')])
    publish(page, base, 5, [picture('山口.png', (180, 320), '#46674e'),
                            picture('山路.png', (640, 360), '#86533b')])
    page.goto(base + '/admin/collaborative/upload#teacher-camp')
    page.fill('#teacher-camp textarea', '全班的最后一站')
    page.click('#teacher-camp button[type=submit]')
    expect(page.locator('.collaborative-media-item').filter(has_text='全班的最后一站')).to_be_visible()
    page.goto(base + '/admin/collaborative/publish?campaign=1&station=10')
    page.fill('#d-title', '我们的合影与回忆')
    page.click('[name=add_asset_id]')
    expect(page.locator('[data-draft-row]')).to_have_count(1)
    page.once('dialog', lambda dialog: dialog.accept())
    page.click('[value=publish]')
    expect(page.locator('[value=withdraw]')).to_be_visible()
    page.goto(share + '/book')
    expect(page).to_have_title(f'{THEME} · 班级纪念册')
    expect(page.locator('header h1')).to_have_text(THEME)
    expect(page.locator('header ol b')).to_have_text(['05', '06', '10'])
    expect(page.locator('header ol strong')).to_have_text(['静宁', '六盘山', '永坪'])
    headings = ['静宁 · 第5组', '六盘山 · 第6组', '永坪 · 全营共同终点']
    expect(page.locator('article .heading strong')).to_have_text(headings)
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
    expect(page.locator('header h1')).to_be_visible()
    expect(page.locator('article .heading b')).to_have_text(['05', '06', '10'])
    expect(page.locator('article .heading strong:visible')).to_have_text(headings)
    for station, captions in [(6, ['静宁手绘.png']), (5, ['山口.png', '山路.png'])]:
        article = page.locator(f'#station-{station}')
        expect(article.locator('figcaption:visible')).to_have_text(captions)
        assert article.locator('.source a').first.evaluate('a => a.href') == f'{share}/station/{station}#works'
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
    page.unroute('**/media/**')
    page.route('**/book', lambda route: route.abort(), times=1)
    page.locator('nav button').click()
    expect(page.get_by_role('button', name='重试打印')).to_be_visible()
    teacher = page.context.new_page()
    teacher.goto(base + '/admin/collaborative/publish?campaign=1&station=5')
    teacher.once('dialog', lambda dialog: dialog.accept())
    teacher.click('[value=withdraw]')
    expect(teacher.locator('[value=withdraw]')).to_have_count(0)
    teacher.close()
    page.get_by_role('button', name='重试打印').click()
    expect(page.locator('article')).to_have_count(2)
    expect(page.locator('#station-5')).to_have_count(0)
