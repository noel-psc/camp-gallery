"""Use the same teacher navigation on desktop and in the mobile drawer."""
from playwright.sync_api import expect


def sidebar(page):
    menu = page.get_by_role('button', name='菜单', exact=True)
    if menu.is_visible() and menu.get_attribute('aria-expanded') == 'false':
        menu.click()
        expect(menu).to_have_attribute('aria-expanded', 'true')
    panel = page.get_by_role('complementary', name='后台导航')
    expect(panel).to_be_visible()
    return panel


def period_nav(page):
    return sidebar(page).get_by_role('navigation', name='本期导航')


def back_to_projects(page):
    sidebar(page).get_by_role('link', name='研学项目', exact=True).click()
    expect(page.get_by_role('heading', name='研学项目', exact=True)).to_be_visible()


def project_row(page, title):
    return page.get_by_role('article').filter(has=page.get_by_role('heading', name=title, exact=True))
