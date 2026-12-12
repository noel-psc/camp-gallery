const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const source = readFileSync(join(__dirname, '../static/hl-upload.js'), 'utf8');

function makeNode(tag = 'div') {
  const listeners = {};
  const children = [];
  return {
    tagName: tag.toUpperCase(),
    listeners,
    children,
    hidden: false,
    disabled: false,
    checked: false,
    value: '',
    textContent: '',
    dataset: {},
    addEventListener(type, fn) {
      listeners[type] = fn;
    },
    append(...els) {
      children.push(...els);
    },
    replaceChildren(...els) {
      children.length = 0;
      children.push(...els);
    },
    setAttribute() {},
    removeAttribute() {},
  };
}

function setupUpload({ hasUUID = false, xhrBehavior, group } = {}) {
  const fileInput = makeNode('input');
  const bodyInput = makeNode('textarea');
  const titleInput = makeNode('input');
  const csrfInput = makeNode('input');
  csrfInput.value = 'csrf-token';
  const listEl = makeNode('ul');
  const feedbackEl = makeNode('div');
  const statusEl = makeNode('strong');
  const percentEl = makeNode('span');
  const progressEl = makeNode('progress');
  const detailEl = makeNode('p');
  const submitBtn = makeNode('button');
  const retryBtn = makeNode('button');
  retryBtn.hidden = true;

  const form = makeNode('form');
  form.action = '/m/tok-1/upload';
  form.dataset = {
    maxImageMb: '10',
    maxVideoMb: '50',
    maxTextChars: '3000',
    maxSubmitImages: '6',
    maxSubmitVideos: '2',
    maxSubmitMb: '200',
    timeoutMs: '30000',
  };
  form.reportValidity = () => true;
  const selectorMap = {
    '[name="group_id"]': group,
    'input[type="file"]': fileInput,
    'textarea[name="body"]': bodyInput,
    'input[name="title"]': titleInput,
    'input[name="csrf"]': csrfInput,
    '[data-hl-preview-list]': listEl,
    '[data-hl-feedback]': feedbackEl,
    '[data-hl-status]': statusEl,
    '[data-hl-percent]': percentEl,
    'progress': progressEl,
    '[data-hl-detail]': detailEl,
    'button[type="submit"]': submitBtn,
    '[data-hl-retry-failed]': retryBtn,
  };
  form.querySelector = (sel) => selectorMap[sel] || null;

  const calls = [];
  const redirects = [];

  class FakeFormData {
    constructor() { this.fields = []; }
    append(k, v) { this.fields.push([k, v]); }
    get(k) { const f = this.fields.find(([key]) => key === k); return f ? f[1] : null; }
  }

  class FakeXMLHttpRequest {
    constructor() {
      this.listeners = {};
      this.headers = {};
      this.upload = {
        listeners: {},
        addEventListener: (t, fn) => { this.upload.listeners[t] = fn; },
      };
    }
    addEventListener(t, fn) { this.listeners[t] = fn; }
    open(method, url) { this.method = method; this.url = url; }
    setRequestHeader(k, v) { this.headers[k] = v; }
    send(fd) {
      const file = fd.get('files');
      const reqId = fd.get('request_id');
      calls.push({ url: this.url, name: file ? file.name : 'note', requestId: reqId });
      const res = xhrBehavior({ name: file ? file.name : 'note', requestId: reqId, callIndex: calls.length - 1, fd });
      this.upload.listeners.progress?.({ lengthComputable: true, loaded: 50, total: 100 });
      this.upload.listeners.load?.();
      this.status = res.status;
      this.responseText = JSON.stringify(res.body);
      this.listeners.load?.();
    }
  }

  const windowListeners = {};
  const windowObj = {
    crypto: hasUUID ? { randomUUID: () => 'uuid-fixed-1234' } : {},
    location: { assign: (u) => redirects.push(u) },
    addEventListener: (t, fn) => { windowListeners[t] = fn; },
    XMLHttpRequest: FakeXMLHttpRequest,
    FormData: FakeFormData,
  };
  const documentObj = {
    getElementById: () => null,
    querySelectorAll: (sel) => (sel === 'form[data-hl-upload-form]' ? [form] : []),
    createElement: (tag) => makeNode(tag),
  };
  const mod = { exports: {} };
  vm.runInNewContext(source, {
    window: windowObj,
    document: documentObj,
    XMLHttpRequest: FakeXMLHttpRequest,
    FormData: FakeFormData,
    module: mod,
  });
  return { mod, form, fileInput, bodyInput, retryBtn, statusEl, calls, redirects, windowListeners };
}

test('makeId works over plain HTTP without crypto.randomUUID and fileKind maps extensions', () => {
  const ui = setupUpload({ hasUUID: false });
  const id = ui.mod.exports.makeId();
  assert.ok(typeof id === 'string' && id.startsWith('hl-'));
  assert.equal(ui.mod.exports.fileKind('.jpg'), 'image');
  assert.equal(ui.mod.exports.fileKind('.webp'), 'image');
  assert.equal(ui.mod.exports.fileKind('.mov'), 'video');
  assert.equal(ui.mod.exports.fileKind('.docx'), 'doc');
  assert.equal(ui.mod.exports.fileKind('.exe'), '');
});

test('partial failure saves completed files and retry-failed-only keeps stable request_id', async () => {
  let failSecond = true;
  const ui = setupUpload({
    xhrBehavior: ({ name }) => {
      if (failSecond && name === 'b.jpg') {
        return { status: 500, body: { error: '模拟网络抖动' } };
      }
      return { status: 200, body: { ok: true, redirect: '/m/tok-1' } };
    },
  });

  ui.fileInput.files = [
    { name: 'a.jpg', size: 1024 },
    { name: 'b.jpg', size: 2048 },
  ];
  ui.fileInput.listeners.change();

  // Unsaved files trigger beforeunload warning.
  let prevented = false;
  const unloadEvt = { preventDefault() { prevented = true; }, returnValue: undefined };
  ui.windowListeners.beforeunload(unloadEvt);
  assert.equal(prevented, true);

  await ui.form.listeners.submit({ preventDefault() {} });
  // Wait microtasks for async queue.
  await new Promise((r) => setTimeout(r, 10));

  assert.equal(ui.calls.length, 2);
  assert.equal(ui.retryBtn.hidden, false);
  assert.equal(ui.redirects.length, 0);
  const failedRequestId = ui.calls[1].requestId;

  // Retry only failed item (b.jpg).
  failSecond = false;
  await ui.retryBtn.listeners.click();
  await new Promise((r) => setTimeout(r, 10));

  assert.equal(ui.calls.length, 3);
  assert.equal(ui.calls[2].name, 'b.jpg');
  assert.equal(ui.calls[2].requestId, failedRequestId);
  assert.deepEqual(ui.redirects, ['/m/tok-1']);
});

test('reflection note failure enables retry-only button without duplicating saved files', async () => {
  let failNote = true;
  const ui = setupUpload({
    xhrBehavior: ({ name }) => {
      if (failNote && name === 'note') {
        return { status: 500, body: { error: '感想保存超时' } };
      }
      return { status: 200, body: { ok: true, redirect: '/m/tok-1' } };
    },
  });

  ui.fileInput.files = [{ name: 'a.jpg', size: 1024 }];
  ui.fileInput.listeners.change();
  ui.bodyInput.value = '一段难忘的长征研学感想';
  ui.bodyInput.listeners.input();

  await ui.form.listeners.submit({ preventDefault() {} });
  await new Promise((r) => setTimeout(r, 10));

  assert.equal(ui.calls.length, 2);
  assert.equal(ui.retryBtn.hidden, false);
  assert.equal(ui.redirects.length, 0);

  failNote = false;
  await ui.retryBtn.listeners.click();
  await new Promise((r) => setTimeout(r, 10));

  assert.equal(ui.calls.length, 3);
  assert.equal(ui.calls[2].name, 'note');
  assert.deepEqual(ui.redirects, ['/m/tok-1']);
});

test('a retry never changes groups or discards newly selected files', async () => {
  const group = makeNode('select');
  group.value = '8';
  const sent = [];
  const ui = setupUpload({ group, xhrBehavior: ({ fd, callIndex }) => {
    sent.push([fd.get('group_id'), group.disabled]);
    group.value = '9';
    return callIndex === 1 ? { status: 500, body: {} } : { status: 200, body: { ok: true } };
  } });
  const queue = ui.mod.exports.createUploadQueueController(ui.form);
  queue.addFiles([{ name: 'a.jpg', size: 10 }, { name: 'b.jpg', size: 10 }]);
  await queue.runQueue(false);
  assert.deepEqual(sent, [['8', true], ['8', true]]);
  await queue.runQueue(true);
  assert.equal(sent.length, 2);
  group.value = '8';
  queue.addFiles([{ name: 'c.jpg', size: 10 }]);
  await queue.runQueue(true);
  assert.deepEqual(ui.redirects, []);
  assert.equal(queue.isDirty(), true);
  group.value = '8';
  await queue.runQueue(false);
  assert.deepEqual(ui.calls.map((c) => c.name), ['a.jpg', 'b.jpg', 'b.jpg', 'c.jpg']);
});

test('saved upload with draft conflict keeps the warning visible', async () => {
  const ui = setupUpload({ xhrBehavior: () => ({ status: 200, body: { ok: true, draft_warning: '请补选' } }) });
  const queue = ui.mod.exports.createUploadQueueController(ui.form);
  queue.addFiles([{ name: 'a.jpg', size: 10 }]);
  await queue.runQueue(false);
  assert.match(ui.statusEl.textContent, /未加入草稿/);
  assert.deepEqual(ui.redirects, []);
  assert.equal(queue.isDirty(), false);
});
test('oversized docx (> 20 MB) is blocked before upload XHR runs', async () => {
  const ui = setupUpload({
    xhrBehavior: () => ({ status: 200, body: { ok: true } }),
  });

  ui.fileInput.files = [{ name: 'big-report.docx', size: 21 * 1024 * 1024 }];
  ui.fileInput.listeners.change();
  await ui.form.listeners.submit({ preventDefault() {} });
  await new Promise((r) => setTimeout(r, 10));

  assert.equal(ui.calls.length, 0);
  assert.equal(ui.statusEl.textContent, '无法提交');
});
