// @ts-check
(() => {
  'use strict';

  /** @typedef {'image'|'video'|'doc'} FileKind */
  /** @typedef {{requestId: string, state: 'pending'|'uploading'|'failed'|'saved', error: string}} QueueItem */
  /** @typedef {QueueItem & {file: File, kind: FileKind|'', thumbUrl: string}} FileItem */
  /** @typedef {QueueItem & {body: string, length: number}} NoteItem */
  /** @typedef {{ok: true, redirect?: string, draft_warning?: string} | {ok: false, error: string, retry_after?: number}} UploadResponse */

  function makeId() {
    return window.crypto?.randomUUID?.() || `collaborative-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
  }

  /** @returns {QueueItem} */
  function newItem() {
    return { requestId: makeId(), state: 'pending', error: '' };
  }

  /** @param {number} bytes */
  function formatBytes(bytes) {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
  }

  /** @param {string} name @param {Record<string, FileKind>} formats */
  function fileKind(name, formats) {
    const idx = name.lastIndexOf('.');
    return idx < 0 ? '' : formats[name.slice(idx).toLowerCase()] || '';
  }

  /** @param {HTMLFormElement} form */
  function createUploadQueueController(form) {
    /** @param {string} selector */
    const input = (selector) => /** @type {HTMLInputElement} */ (form.querySelector(selector));
    const fileInput = input('input[type="file"][multiple]');
    const cameraInput = input('[data-collaborative-camera]');
    const bodyInput = /** @type {HTMLTextAreaElement} */ (form.querySelector('textarea[name="body"]'));
    const titleInput = input('input[name="title"]');
    const csrfInput = input('input[name="csrf"]');
    const autoDraftInput = input('input[name="auto_draft"]');
    const studentIdInput = /** @type {HTMLSelectElement} */ (form.querySelector('[name="student_id"]'));
    const groupIdInput = /** @type {HTMLSelectElement} */ (form.querySelector('[name="group_id"]'));
    const backfillInput = input('input[name="backfill_confirm"]');
    const listEl = /** @type {HTMLElement} */ (form.querySelector('[data-collaborative-preview-list]'));
    const feedbackEl = /** @type {HTMLElement} */ (form.querySelector('[data-collaborative-feedback]'));
    const statusEl = /** @type {HTMLElement} */ (form.querySelector('[data-collaborative-status]'));
    const percentEl = /** @type {HTMLElement} */ (form.querySelector('[data-collaborative-percent]'));
    const progressEl = /** @type {HTMLProgressElement} */ (form.querySelector('progress'));
    const detailEl = /** @type {HTMLElement} */ (form.querySelector('[data-collaborative-detail]'));
    const submitBtn = /** @type {HTMLButtonElement} */ (form.querySelector('button[type="submit"]'));
    const retryBtn = /** @type {HTMLButtonElement} */ (form.querySelector('[data-collaborative-retry-failed]'));
    const writeBtn = /** @type {HTMLButtonElement} */ (form.querySelector('[data-collaborative-write]'));
    const writeArea = /** @type {HTMLElement} */ (form.querySelector('#collaborative-write-area'));
    const charCountEl = form.querySelector('[data-collaborative-char-count]');
    /** @type {Record<string, FileKind>} */
    const formats = JSON.parse(/** @type {string} */ (form.dataset.formats));
    const limits = {
      image: Number(form.dataset.maxImageMb),
      video: Number(form.dataset.maxVideoMb),
      doc: Number(form.dataset.maxDocMb),
      maxFiles: Number(form.dataset.maxFiles),
      maxTextChars: Number(form.dataset.maxTextChars),
      maxSubmitImages: Number(form.dataset.maxSubmitImages),
      maxSubmitVideos: Number(form.dataset.maxSubmitVideos),
      maxSubmitMB: Number(form.dataset.maxSubmitMb),
      timeoutMs: Number(form.dataset.timeoutMs),
    };

    /** @type {FileItem[]} */
    let entries = [];
    /** @type {NoteItem | null} */
    let note = null;
    /** @type {{student: string, group: string, url: string} | null} */
    let batchTarget = null;
    let batchId = makeId();
    let draftWarning = '';
    let busy = false;
    let retryAt = 0;

    if (writeBtn) {
      form.dataset.enhanced = '';
      writeBtn.hidden = false;
      writeArea.hidden = !bodyInput.value;
      writeBtn.setAttribute('aria-expanded', String(!writeArea.hidden));
      writeBtn.addEventListener('click', () => {
        writeArea.hidden = false;
        writeBtn.setAttribute('aria-expanded', 'true');
        bodyInput.focus();
      });
    }

    function isDirty() {
      return busy || entries.some((item) => item.state !== 'saved') || Boolean(note && note.state !== 'saved');
    }

    /** @param {FileItem} item */
    function revokeEntryThumb(item) {
      if (item.thumbUrl) window.URL.revokeObjectURL(item.thumbUrl);
    }

    function resetCompletedBatch() {
      if (isDirty() || !batchTarget) return;
      entries.forEach(revokeEntryThumb);
      entries = [];
      batchId = makeId();
      batchTarget = null;
      draftWarning = '';
    }

    /** @param {string} state @param {string} status @param {number|null} pct @param {string} detail */
    function showFeedback(state, status, pct, detail) {
      feedbackEl.hidden = false;
      feedbackEl.dataset.state = state;
      statusEl.textContent = status;
      percentEl.textContent = pct === null ? '' : `${pct}%`;
      progressEl.hidden = state === 'error';
      if (pct === null) progressEl.removeAttribute('value');
      else progressEl.value = pct;
      detailEl.textContent = detail;
    }

    /** @param {FileItem[]} files @param {NoteItem|null} text */
    function validationError(files, text) {
      if (text && text.length > limits.maxTextChars) {
        return `文字感想最多 ${limits.maxTextChars} 字，请精简后提交。`;
      }
      let images = 0;
      let videos = 0;
      let bytes = 0;
      let count = 0;
      for (const item of entries) {
        if (files !== entries && item.state !== 'saved' && !files.includes(item)) continue;
        const { kind, file } = item;
        if (!kind) return `不支持 ${file.name} 的格式，请移除后换一个文件。`;
        if (!file.size) return `${file.name} 是空文件，请移除后重新选择。`;
        if (file.size > limits[kind] * 1024 * 1024) return `${file.name} 超过上限 ${limits[kind]} MB。`;
        if (kind === 'image') images++;
        if (kind === 'video') videos++;
        bytes += file.size;
        count++;
      }
      if (images > limits.maxSubmitImages) return `每次最多提交 ${limits.maxSubmitImages} 张图片。`;
      if (videos > limits.maxSubmitVideos) return `每次最多提交 ${limits.maxSubmitVideos} 段视频。`;
      if (count > limits.maxFiles) return `每次最多提交 ${limits.maxFiles} 个文件。`;
      if (bytes > limits.maxSubmitMB * 1024 * 1024) return `单次合计不能超过 ${limits.maxSubmitMB} MB。`;
      return '';
    }

    function updateSelection() {
      const error = validationError(entries, note);
      if (error) showFeedback('error', '无法提交', null, error);
      else if (!draftWarning && !hasFailures()) feedbackEl.hidden = true;
      retryBtn.hidden = busy || !hasFailures();
    }

    function hasFailures() {
      return note?.state === 'failed' || entries.some((item) => item.state === 'failed');
    }

    function renderQueue() {
      listEl.replaceChildren();
      listEl.hidden = entries.length === 0;
      for (const item of entries) {
        const li = document.createElement('li');
        li.className = 'collaborative-preview-item';
        if (item.thumbUrl) {
          const thumb = document.createElement('img');
          thumb.className = 'collaborative-preview-thumb';
          thumb.src = item.thumbUrl;
          thumb.alt = '';
          li.append(thumb);
        }
        const info = document.createElement('span');
        const label = { saved: '已保存', failed: item.error, uploading: '上传中', pending: '待上传' }[item.state];
        info.textContent = `${item.file.name} (${formatBytes(item.file.size)}) · ${label}`;
        li.append(info);
        if (item.state !== 'saved' && !busy) {
          const rm = document.createElement('button');
          rm.type = 'button';
          rm.className = 'collaborative-btn collaborative-btn-soft collaborative-btn-sm';
          rm.textContent = '移除';
          rm.setAttribute('aria-label', `移除 ${item.file.name}`);
          rm.addEventListener('click', () => {
            revokeEntryThumb(item);
            entries = entries.filter((entry) => entry !== item);
            updateSelection();
            renderQueue();
          });
          li.append(rm);
        }
        listEl.append(li);
      }
      retryBtn.hidden = busy || !hasFailures();
    }

    /** @param {FileList|File[]} fileList */
    function addFiles(fileList) {
      if (busy || !fileList.length) return;
      resetCompletedBatch();
      for (const file of Array.from(fileList)) {
        const kind = fileKind(file.name, formats);
        const thumbUrl = kind === 'image' && file.size <= limits.image * 1024 * 1024
          ? window.URL?.createObjectURL?.(file) || '' : '';
        entries.push({ ...newItem(), file, kind, thumbUrl });
      }
      updateSelection();
      renderQueue();
    }

    for (const picker of [fileInput, cameraInput]) {
      picker?.addEventListener('change', () => {
        if (picker.files) addFiles(picker.files);
        picker.value = '';
      });
    }

    function updateNote() {
      const body = bodyInput.value.trim();
      if (body !== (note?.body || '')) {
        resetCompletedBatch();
        note = body ? { ...newItem(), body, length: Array.from(body).length } : null;
        if (!entries.length) listEl.hidden = true;
      }
      if (charCountEl) charCountEl.textContent = `${note?.length || 0} / ${limits.maxTextChars} 字`;
      updateSelection();
    }
    bodyInput.addEventListener('input', updateNote);
    updateNote();

    /**
     * @param {string} url @param {FormData} fd @param {string} requestId
     * @param {(percent: number|null, detail: string) => void} onProgress
     * @returns {Promise<Extract<UploadResponse, {ok: true}>>}
     */
    function sendOneXHR(url, fd, requestId, onProgress) {
      /** @typedef {(sent: number, total: number, message: string) => void} ChunkProgress */
      /** @typedef {(url: string, body: FormData, timeout: number, update: ChunkProgress) => Promise<Extract<UploadResponse, {ok: true}>>|null} ChunkTransport */
      const transport = /** @type {Window & {campChunks?: ChunkTransport}} */ (window);
      const transfer = transport.campChunks?.(url, fd, limits.timeoutMs, (sent, total, message) => {
        onProgress(Math.floor(sent * 100 / total), message || `${formatBytes(sent)} / ${formatBytes(total)}`);
      });
      if (transfer) return transfer.catch(err => {
        if (err.retryAfter) retryAt = Date.now() + err.retryAfter * 1000;
        throw err;
      });
      return new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.upload.addEventListener('progress', (event) => {
          if (event.lengthComputable && event.total > 0) {
            onProgress(Math.floor(event.loaded / event.total * 100), `${formatBytes(event.loaded)} / ${formatBytes(event.total)}`);
          } else {
            onProgress(null, `已发送 ${formatBytes(event.loaded)}`);
          }
        });
        xhr.upload.addEventListener('load', () => onProgress(100, '传输完成，正在保存…'));
        xhr.addEventListener('load', () => {
          /** @type {UploadResponse|null} */
          let payload = null;
          try { payload = JSON.parse(xhr.responseText); } catch { /* Non-JSON response from the server. */ }
          if (xhr.status >= 200 && xhr.status < 300 && payload?.ok === true) {
            resolve(payload);
            return;
          }
          const failure = payload?.ok === true ? null : payload;
          if (xhr.status === 429) {
            const seconds = failure?.retry_after || Number(xhr.getResponseHeader?.('Retry-After')) || 5;
            retryAt = Date.now() + seconds * 1000;
            reject(new Error(`上传人数较多，请等 ${seconds} 秒再重试。`));
            return;
          }
          reject(new Error(failure?.error || `上传未完成（状态 ${xhr.status}）`));
        });
        xhr.addEventListener('error', () => reject(new Error('网络连接中断，请恢复网络后重试。')));
        xhr.addEventListener('abort', () => reject(new Error('上传已中止。')));
        xhr.addEventListener('timeout', () => reject(new Error('上传等待超时，请重试。')));
        xhr.open('POST', url);
        xhr.timeout = limits.timeoutMs;
        xhr.setRequestHeader('Accept', 'application/json');
        xhr.setRequestHeader('X-Upload-ID', requestId);
        xhr.send(fd);
      });
    }

    /** @param {boolean} onlyFailed */
    async function runQueue(onlyFailed) {
      if (busy || !form.reportValidity()) return;
      if (retryAt > Date.now()) {
        showFeedback('error', '请稍候', null, `请等 ${Math.ceil((retryAt - Date.now()) / 1000)} 秒再重试。`);
        return;
      }
      /** @param {QueueItem} item */
      const include = (item) => onlyFailed ? item.state === 'failed' : item.state !== 'saved';
      const files = entries.filter(include);
      const text = note && include(note) ? note : null;
      const error = validationError(files, text);
      if (error || (!files.length && !text)) {
        showFeedback('error', '无法提交', null, error || '请先选择文件或填写感想。');
        return;
      }
      const student = studentIdInput?.value || '';
      const group = groupIdInput?.value || '';
      const url = form.action;
      if (batchTarget && (batchTarget.student !== student || batchTarget.group !== group || batchTarget.url !== url)) {
        showFeedback('error', '上传对象已变更', null, '请切回原来的学生或小组后重试。');
        return;
      }
      batchTarget = { student, group, url };
      const title = titleInput.value;
      const autoDraft = autoDraftInput?.checked;
      const backfill = backfillInput?.checked;
      const controls = [submitBtn, retryBtn, fileInput, cameraInput, writeBtn, studentIdInput, groupIdInput,
        titleInput, bodyInput, autoDraftInput, backfillInput, input('#collaborative-student-filter'),
        (studentIdInput || groupIdInput) && /** @type {HTMLInputElement} */ (document.getElementById('collaborative-group-lock'))]
        .filter((el) => el && !el.disabled);
      busy = true;
      controls.forEach((el) => { el.disabled = true; });
      let redirectTarget = '';
      /** @type {(FileItem|NoteItem)[]} */
      const queue = files;
      if (text) queue.push(text);
      let failure = '';
      let completedBytes = 0;
      const totalBytes = queue.reduce((sum, item) => sum + ('file' in item ? item.file.size : 0), 0);
      try {
        for (const [i, item] of queue.entries()) {
          if (retryAt > Date.now()) {
            item.state = 'failed';
            item.error = '等待重试';
            continue;
          }
          item.state = 'uploading';
          item.error = '';
          renderQueue();
          const fd = new FormData();
          fd.append('csrf', csrfInput.value);
          fd.append('request_id', item.requestId);
          fd.append('batch_id', batchId);
          if (title) fd.append('title', title);
          if (autoDraft) fd.append('auto_draft', '1');
          if (student) fd.append('student_id', student);
          if (group) fd.append('group_id', group);
          if (backfill) fd.append('backfill_confirm', '1');
          if ('file' in item) fd.append('files', item.file);
          else fd.append('body', item.body);
          const size = 'file' in item ? item.file.size : 0;
          const label = 'file' in item ? item.file.name : '文字感想';
          const status = `正在提交（${i + 1}/${queue.length}）`;
          showFeedback('uploading', status, null, label);
          try {
            const resp = await sendOneXHR(url, fd, item.requestId, (pct, detail) => {
              const overall = pct === null || !totalBytes ? pct : Math.floor((completedBytes * 100 + size * pct) / totalBytes);
              showFeedback('uploading', status, overall, `${label}：${detail}`);
            });
            item.state = 'saved';
            completedBytes += size;
            if (resp.draft_warning) draftWarning = resp.draft_warning;
            if (resp.redirect) redirectTarget = resp.redirect;
          } catch (err) {
            item.state = 'failed';
            item.error = err instanceof Error ? err.message : '上传失败';
            failure = `${label}：${item.error}`;
          }
        }
        const saved = entries.filter((item) => item.state === 'saved').length + Number(note?.state === 'saved');
        if (failure) {
          showFeedback('error', `已保存 ${saved} 项，仍有内容未完成`, null, `${failure} 已保存的内容不用再传。${draftWarning}`);
        } else if (entries.some((item) => item.state === 'pending') || note?.state === 'pending') {
          showFeedback('saving', '失败项已保存', 100, `还有新选的内容，请再次提交。${draftWarning}`);
        } else if (draftWarning) {
          showFeedback('error', '素材已保存，部分未加入草稿', 100, draftWarning);
        } else {
          showFeedback('done', '全部保存成功', 100, `共保存 ${saved} 项，正在刷新…`);
          window.location.assign(redirectTarget || window.location.href || url);
        }
      } finally {
        busy = false;
        controls.forEach((el) => { el.disabled = false; });
        renderQueue();
      }
    }

    form.addEventListener('submit', (event) => {
      event.preventDefault();
      return runQueue(false);
    });
    retryBtn.addEventListener('click', () => runQueue(true));
    return { isDirty, addFiles, runQueue };
  }

  /** @type {ReturnType<typeof createUploadQueueController>[]} */
  const controllers = [];
  document.querySelectorAll('form[data-collaborative-upload-form]').forEach((form) => {
    if (window.XMLHttpRequest && window.FormData) {
      controllers.push(createUploadQueueController(/** @type {HTMLFormElement} */ (form)));
    }
  });
  window.addEventListener('beforeunload', (event) => {
    if (controllers.some((c) => c.isDirty())) {
      event.preventDefault();
      event.returnValue = '';
    }
  });

  const mod = /** @type {typeof globalThis & { module?: {exports: object} }} */ (globalThis).module;
  if (mod?.exports) mod.exports = { makeId, fileKind, createUploadQueueController };
})();
