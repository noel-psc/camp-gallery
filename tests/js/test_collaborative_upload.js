const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const source = readFileSync(join(__dirname, '../../web/static/collaborative-upload.js'), 'utf8');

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

const formats = { '.jpg': 'image', '.png': 'image', '.webp': 'image', '.mov': 'video', '.docx': 'doc' };

function setupUpload({ hasUUID = false, xhrBehavior, group, student, limits } = {}) {
  const fileInput = makeNode('input');
  const cameraInput = makeNode('input');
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
    formats: JSON.stringify(formats),
    maxFiles: '10',
    maxDocMb: '20',
    maxImageMb: '10',
    maxVideoMb: '50',
    maxTextChars: '3000',
    maxSubmitImages: '6',
    maxSubmitVideos: '2',
    maxSubmitMb: '200',
    timeoutMs: '30000',
    ...limits,
  };
  form.reportValidity = () => true;
  const selectorMap = {
    '[name="group_id"]': group,
    '[name="student_id"]': student,
    'input[type="file"][multiple]': fileInput,
    '[data-collaborative-camera]': cameraInput,
    'textarea[name="body"]': bodyInput,
    'input[name="title"]': titleInput,
    'input[name="csrf"]': csrfInput,
    '[data-collaborative-preview-list]': listEl,
    '[data-collaborative-feedback]': feedbackEl,
    '[data-collaborative-status]': statusEl,
    '[data-collaborative-percent]': percentEl,
    'progress': progressEl,
    '[data-collaborative-detail]': detailEl,
    'button[type="submit"]': submitBtn,
    '[data-collaborative-retry-failed]': retryBtn,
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
      calls.push({ url: this.url, name: file ? file.name : 'note', requestId: reqId, batchId: fd.get('batch_id'), header: this.headers['X-Upload-ID'] });
      const res = xhrBehavior({ name: file ? file.name : 'note', requestId: reqId, callIndex: calls.length - 1, fd });
      this.upload.listeners.progress?.({ lengthComputable: true, loaded: 50, total: 100 });
      this.upload.listeners.load?.();
      if (res.event) return this.listeners[res.event]();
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
    querySelectorAll: (sel) => (sel === 'form[data-collaborative-upload-form]' ? [form] : []),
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
  return { mod, form, fileInput, cameraInput, bodyInput, retryBtn, statusEl, detailEl, listEl, feedbackEl, calls, redirects, windowListeners };
}

test('makeId works over plain HTTP without crypto.randomUUID and fileKind maps extensions', () => {
  const ui = setupUpload({ hasUUID: false });
  const id = ui.mod.exports.makeId();
  assert.ok(typeof id === 'string' && id.startsWith('collaborative-'));
  assert.equal(ui.mod.exports.fileKind('作品.JPG', formats), 'image');
  assert.equal(ui.mod.exports.fileKind('作品.webp', formats), 'image');
  assert.equal(ui.mod.exports.fileKind('作品.mov', formats), 'video');
  assert.equal(ui.mod.exports.fileKind('作品.docx', formats), 'doc');
  assert.equal(ui.mod.exports.fileKind('作品.exe', formats), '');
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

  assert.equal(ui.calls.length, 2);
  assert.equal(ui.retryBtn.hidden, false);
  assert.equal(ui.redirects.length, 0);
  const failedRequestId = ui.calls[1].requestId;

  // Retry only failed item (b.jpg).
  failSecond = false;
  await ui.retryBtn.listeners.click();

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

  assert.equal(ui.calls.length, 2);
  assert.equal(ui.retryBtn.hidden, false);
  assert.equal(ui.redirects.length, 0);

  failNote = false;
  await ui.retryBtn.listeners.click();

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

  assert.equal(ui.calls.length, 0);
  assert.equal(ui.statusEl.textContent, '无法提交');
});

test('a lost note response pins the student and retry skips new files', async () => {
  const student = makeNode('select');
  student.value = '11';
  const ui = setupUpload({ student, xhrBehavior: ({ callIndex }) => callIndex === 0
    ? { event: 'error' } : { status: 200, body: { ok: true, redirect: '/inbox' } } });
  ui.bodyInput.value = '研学记录';
  ui.bodyInput.listeners.input();
  const submit = () => ui.form.listeners.submit({ preventDefault() {} });
  await Promise.all([submit(), submit()]);
  assert.equal(ui.calls.length, 1);
  assert.match(ui.detailEl.textContent, /网络连接中断/);
  student.value = '12';
  await ui.retryBtn.listeners.click();
  assert.equal(ui.calls.length, 1);
  assert.match(ui.statusEl.textContent, /对象已变更/);
  student.value = '11';
  ui.cameraInput.files = [{ name: 'new.jpg', size: 123 }];
  ui.cameraInput.listeners.change();
  await ui.retryBtn.listeners.click();
  assert.deepEqual(ui.calls[1], ui.calls[0]);
  assert.equal(ui.calls[1].requestId, ui.calls[1].header);
  assert.deepEqual(ui.redirects, []);
  await submit();
  assert.deepEqual(ui.calls.map((c) => c.name), ['note', 'note', 'new.jpg']);
  assert.deepEqual(ui.redirects, ['/inbox']);
});

test('retrying a file leaves a newly written reflection pending', async () => {
  const ui = setupUpload({ xhrBehavior: ({ callIndex }) => callIndex === 0
    ? { event: 'timeout' } : { status: 200, body: { ok: true, redirect: '/done' } } });
  ui.fileInput.files = [{ name: 'a.jpg', size: 123 }];
  ui.fileInput.listeners.change();
  await ui.form.listeners.submit({ preventDefault() {} });
  ui.bodyInput.value = '新感想';
  ui.bodyInput.listeners.input();
  await ui.retryBtn.listeners.click();
  assert.deepEqual(ui.calls.map((c) => c.name), ['a.jpg', 'a.jpg']);
  assert.deepEqual(ui.redirects, []);
  await ui.form.listeners.submit({ preventDefault() {} });
  assert.equal(ui.calls[2].name, 'note');
  assert.deepEqual(ui.redirects, ['/done']);
});

test('the batch file cap is independent of image and video caps', () => {
  const ui = setupUpload({ limits: { maxFiles: '5', maxSubmitImages: '1', maxSubmitVideos: '1' } });
  ui.fileInput.files = Array.from({ length: 5 }, (_, i) => ({ name: `${i}.docx`, size: 1024 }));
  ui.fileInput.listeners.change();
  assert.equal(ui.feedbackEl.hidden, true);
  ui.fileInput.files = [{ name: 'photo.jpg', size: 1024 }];
  ui.fileInput.listeners.change();
  assert.match(ui.detailEl.textContent, /5 个文件/);
  assert.equal(ui.calls.length, 0);
});

test('server limits are shown immediately and clear when corrected', () => {
  const ui = setupUpload({ limits: { maxTextChars: '2', maxSubmitImages: '1', maxDocMb: '1' } });
  ui.fileInput.files = [{ name: 'large.docx', size: 1048577 }];
  ui.fileInput.listeners.change();
  assert.match(ui.detailEl.textContent, /1 MB/);
  ui.listEl.children[0].children.at(-1).listeners.click();
  assert.equal(ui.feedbackEl.hidden, true);
  ui.bodyInput.value = '研学营';
  ui.bodyInput.listeners.input();
  assert.match(ui.detailEl.textContent, /2 字/);
  ui.bodyInput.value = '研学';
  ui.bodyInput.listeners.input();
  assert.equal(ui.feedbackEl.hidden, true);
  ui.fileInput.files = [{ name: 'a.jpg', size: 1 }, { name: 'b.png', size: 1 }];
  ui.fileInput.listeners.change();
  assert.match(ui.detailEl.textContent, /1 张图片/);
  assert.equal(ui.calls.length, 0);
});

test('a busy server defers the rest of the queue and blocks immediate repeat clicks', async () => {
  const ui = setupUpload({ xhrBehavior: () => ({ status: 429, body: { ok: false, error: '繁忙', retry_after: 30 } }) });
  ui.fileInput.files = [{ name: 'a.jpg', size: 1 }, { name: 'b.jpg', size: 1 }];
  ui.fileInput.listeners.change();
  await ui.form.listeners.submit({ preventDefault() {} });
  assert.match(ui.detailEl.textContent, /30 秒/);
  assert.equal(ui.retryBtn.hidden, false);
  await ui.retryBtn.listeners.click();
  assert.equal(ui.calls.length, 1);
});
