const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const source = readFileSync(join(__dirname, '../../web/static/collaborative-admin.js'), 'utf8');

function events() {
  const listeners = {};
  return {
    addEventListener(type, fn) { listeners[type] = fn; },
    removeEventListener(type, fn) { if (listeners[type] === fn) delete listeners[type]; },
    fire(type, event = {}) { listeners[type]?.(event); },
  };
}

function load(nodes, query = () => [], archived = false) {
  const window = events();
  const document = {
    body: { dataset: { collaborativeArchived: archived ? '1' : '0' } },
    getElementById: (id) => nodes[id],
    querySelectorAll: query,
  };
  vm.runInNewContext(source, { document, window, FormData: function(form) { return form.values(); } });
  return window;
}

test('teacher upload locks to the group number, not a matching database ID', () => {
  const lock = { ...events(), dataset: { campaign: '2' }, value: '' };
  const target = {
    ...events(), dataset: {}, value: '',
    options: [{ value: '10', dataset: { groupNo: '1' } }, { value: '19', dataset: { groupNo: '10' } }],
  };
  const window = load({ 'collaborative-group-lock': lock }, (selector) => selector.includes('group-select') ? [target] : []);
  const stored = new Map();
  window.localStorage = { getItem: (key) => stored.get(key), setItem: (key, value) => stored.set(key, value) };
  lock.value = '10';
  lock.fire('change');
  assert.equal(target.value, '19');
});
test('inbox selects only the current page, including partial selection and clear', () => {
  const boxes = [events(), events()];
  const buttons = [{ type: 'submit' }, { type: 'submit' }];
  const all = { ...events(), parentElement: { hidden: true } };
  const count = {};
  load({
    'collaborative-inbox-all': all, 'collaborative-inbox-count': count, 'collaborative-inbox-batch': { elements: [...buttons, ...boxes] },
  }, (selector) => selector.includes('asset_id') ? boxes : []);
  assert.ok(buttons.every((button) => button.disabled));
  boxes[0].checked = true;
  boxes[0].fire('change');
  assert.ok(all.indeterminate);
  assert.ok(buttons.every((button) => !button.disabled));
  all.checked = true;
  all.fire('change');
  assert.ok(boxes.every((box) => box.checked));
  assert.equal(count.textContent, '本页已选 2 条');
  all.checked = false;
  all.fire('change');
  assert.ok(boxes.every((box) => !box.checked));
  assert.ok(buttons.every((button) => button.disabled));
});

test('archived campaigns keep preview, withdrawal, backfill and campaign management available', () => {
  function form(path, ...actions) {
    const elements = actions.map((value) => ({ value, disabled: false }));
    return {
      elements,
      getAttribute: () => `/admin/collaborative/${path}?campaign=22`,
      querySelector: (selector) => elements.find((el) => selector === `[name="action"][value="${el.value}"]`),
    };
  }
  const roster = form('students', 'preview', 'commit');
  const blocked = [form('stations', 'save'), form('groups', 'save'), form('students', 'reset_token'),
    form('inbox/add-to-draft', 'batch'), form('assets/222', 'delete'), form('publish', 'save_draft', 'publish')];
  const allowed = [form('publish', 'withdraw'), form('upload', 'backfill'), form('campaigns', 'save')];
  load({}, (selector) => selector === 'form[method="post"]' ? [roster, ...blocked, ...allowed] : [], true);
  assert.deepEqual(roster.elements.map((el) => el.disabled), [false, true]);
  assert.ok(blocked.every((item) => item.elements.every((el) => el.disabled)));
  assert.ok(allowed.every((item) => item.elements.every((el) => !el.disabled)));
});

function editor() {
  const form = events();
  const list = events();
  const rows = [1, 2].map((id) => ({
    id, querySelector: () => null,
    get previousElementSibling() { return rows[rows.indexOf(this) - 1]; },
    get nextElementSibling() { return rows[rows.indexOf(this) + 1]; },
    remove() { rows.splice(rows.indexOf(this), 1); },
  }));
  list.querySelectorAll = () => rows;
  list.insertBefore = (row, next) => {
    row.remove();
    rows.splice(rows.indexOf(next), 0, row);
  };
  form.title = '原文';
  form.cover = 1;
  form.values = () => [
    ['draft_title', form.title], ['cover_asset_id', form.cover], ...rows.map((row) => ['item_asset_id', row.id]),
  ];
  const window = load({ 'collaborative-draft-form': form, 'collaborative-draft-items-list': list });
  function warns() {
    let warned = false;
    window.fire('beforeunload', { preventDefault() { warned = true; } });
    return warned;
  }
  function click(index, action) {
    list.fire('click', { target: { closest: (selector) => {
      if (selector === '[data-draft-row]') return rows[index];
      return selector === `[data-draft-${action}]`;
    } } });
  }
  return { form, warns, click };
}

test('draft warns on editing text or cover, not after undo or successful form submission', () => {
  const { form, warns } = editor();
  assert.equal(warns(), false);
  form.title = '新标题';
  form.fire('input');
  assert.equal(warns(), true);
  form.title = '原文';
  form.fire('input');
  assert.equal(warns(), false);
  const cover = editor();
  cover.form.cover = 2;
  cover.form.fire('change');
  assert.equal(cover.warns(), true);
  cover.form.fire('submit', { defaultPrevented: true });
  assert.equal(cover.warns(), true);
  cover.form.fire('submit');
  assert.equal(cover.warns(), false);
});

test('draft warns on a move or removal even without a text edit', () => {
  const { warns, click } = editor();
  click(0, 'up');
  assert.equal(warns(), false);
  click(0, 'down');
  assert.equal(warns(), true);
  click(1, 'up');
  assert.equal(warns(), false);
  const second = editor();
  second.click(1, 'remove');
  assert.equal(second.warns(), true);
});
