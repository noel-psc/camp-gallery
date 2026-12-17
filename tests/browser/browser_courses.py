"""Create the ordinary course used by individual-submission browser cases."""


def create_student_course(page, base):
    settings = base + '/admin/collaborative/campaigns?campaign=1'
    page.goto(settings)
    csrf = page.locator('.course-form input[name=csrf]').input_value()
    result = page.request.post(settings, form={
        'csrf': csrf, 'action': 'create', 'title': '校园观察课', 'course': 'custom',
        'groups': '9', 'stations': '10', 'deadline': '2099-01-01T12:00',
    }, max_redirects=0)
    assert result.status == 303 and 'students?campaign=2&' in result.headers['location']
    page.goto(base + '/admin/collaborative/stations?campaign=2')
    form = page.locator('form:has([name=task_summary])').first
    form.locator('[name=task_summary]').fill('每人交一份校园观察记录。')
    form.locator('button[type=submit]').click()
