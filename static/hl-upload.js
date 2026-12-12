(() => {
  'use strict';

  function makeId() {
    if (window.crypto?.randomUUID) {
      return window.crypto.randomUUID();
    }
    return `hl-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
  }

  function formatBytes(bytes) {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
  }

  function fileExt(name) {
    const idx = String(name || '').lastIndexOf('.');
    return idx >= 0 ? name.slice(idx).toLowerCase() : '';
  }

  function fileKind(ext) {
    if (['.jpg', '.jpeg', '.png', '.webp'].includes(ext)) return 'image';
    if (['.mp4', '.mov', '.webm'].includes(ext)) return 'video';
    if (ext === '.docx') return 'doc';
    return '';
  }

  function createUploadQueueController(form) {
    const fileInput = form.querySelector('input[type="file"]');
    const bodyInput = form.querySelector('textarea[name="body"]');
    const titleInput = form.querySelector('input[name="title"]');
    const csrfInput = form.querySelector('input[name="csrf"]');
    const autoDraftInput = form.querySelector('input[name="auto_draft"]');
    const studentIdInput = form.querySelector('[name="student_id"]');
    const groupIdInput = form.querySelector('[name="group_id"]');
    const backfillInput = form.querySelector('input[name="backfill_confirm"]');
    const listEl = form.querySelector('[data-hl-preview-list]');
    const feedbackEl = form.querySelector('[data-hl-feedback]');
    const statusEl = form.querySelector('[data-hl-status]');
    const percentEl = form.querySelector('[data-hl-percent]');
    const progressEl = form.querySelector('progress');
    const detailEl = form.querySelector('[data-hl-detail]');
    const submitBtn = form.querySelector('button[type="submit"]');
    const retryBtn = form.querySelector('[data-hl-retry-failed]');

    const limits = {
      maxImageMB: Number(form.dataset.maxImageMb) || 10,
      maxVideoMB: Number(form.dataset.maxVideoMb) || 50,
      maxTextChars: Number(form.dataset.maxTextChars) || 3000,
      maxSubmitImages: Number(form.dataset.maxSubmitImages) || 6,
      maxSubmitVideos: Number(form.dataset.maxSubmitVideos) || 2,
      maxSubmitMB: Number(form.dataset.maxSubmitMb) || 200,
      timeoutMs: Number(form.dataset.timeoutMs) || 31 * 60 * 1000,
    };

    let entries = [];
    let batchId = makeId();
    let noteRequestId = makeId();
    let noteSaved = false;
    let noteFailed = false;
    let batchTarget = null;
    let draftWarning = '';
    let busy = false;
    let dirty = false;
    const maxDocMB = Number(form.dataset.maxDocMb) || 20;
    const charCountEl = form.querySelector('[data-hl-char-count]');

    function updateCharCount() {
      if (!charCountEl || !bodyInput) return;
      const len = Array.from(bodyInput.value || '').length;
      charCountEl.textContent = `${len} / ${limits.maxTextChars} 字`;
    }
    updateCharCount();

    function revokeEntryThumb(item) {
      if (item.thumbUrl && window.URL?.revokeObjectURL) {
        try { window.URL.revokeObjectURL(item.thumbUrl); } catch { /* ignore */ }
        item.thumbUrl = '';
      }
    }

    function isDirty() {
      return busy || entries.some((item) => item.state !== 'saved') || (!noteSaved && Boolean(bodyInput?.value.trim()));
    }

    function updateDirty() {
      dirty = isDirty();
    }

    function renderQueue() {
      if (!listEl) return;
      listEl.replaceChildren();
      listEl.hidden = entries.length === 0;
      entries.forEach((item) => {
        const li = document.createElement('li');
        li.className = 'hl-preview-item';
        if (item.thumbUrl) {
          const thumb = document.createElement('img');
          thumb.className = 'hl-preview-thumb';
          thumb.src = item.thumbUrl;
          thumb.alt = item.file.name;
          li.append(thumb);
        }
        const info = document.createElement('span');
        const label = item.state === 'saved'
          ? '已保存'
          : item.state === 'failed'
            ? `需重试：${item.error}`
            : item.state === 'uploading'
              ? '上传中'
              : '待上传';
        info.textContent = `${item.file.name} (${formatBytes(item.file.size)}) · ${label}`;
        li.append(info);
        if (item.state !== 'saved' && !busy) {
          const rm = document.createElement('button');
          rm.type = 'button';
          rm.className = 'hl-btn hl-btn-soft hl-btn-sm';
          rm.textContent = '移除';
          rm.addEventListener('click', () => {
            revokeEntryThumb(item);
            entries = entries.filter((x) => x.id !== item.id);
            if (!entries.length && !noteFailed) batchTarget = null;
            updateDirty();
            renderQueue();
          });
          li.append(rm);
        }
        listEl.append(li);
      });
      if (retryBtn) {
        retryBtn.hidden = busy || (!entries.some((item) => item.state === 'failed') && !noteFailed);
      }
    }

    function addFiles(fileList) {
      if (busy) return;
      const incoming = Array.from(fileList || []);
      if (!incoming.length) return;
      if (entries.every((item) => item.state === 'saved')) {
        entries.forEach(revokeEntryThumb);
        entries = [];
        batchId = makeId();
        if (!noteFailed) {
          batchTarget = null;
          draftWarning = '';
        }
      }
      const rejected = [];
      incoming.forEach((file) => {
        const kind = fileKind(fileExt(file.name));
        let thumbUrl = '';
        if (kind === 'image' && window.URL?.createObjectURL) {
          try { thumbUrl = window.URL.createObjectURL(file); } catch { thumbUrl = ''; }
        }
        entries.push({
          id: makeId(),
          requestId: makeId(),
          file,
          kind,
          thumbUrl,
          state: 'pending',
          error: '',
        });
        if (!kind) rejected.push(`${file.name}（格式不支持）`);
      });
      if (fileInput) fileInput.value = '';
      if (rejected.length) {
        showFeedback('error', '含不支持的文件格式', 0, `已识别到不支持的文件：${rejected.join('、')}，请移除后提交。`);
      }
      updateDirty();
      renderQueue();
    }

    fileInput?.addEventListener('change', () => addFiles(fileInput.files));
    bodyInput?.addEventListener('input', () => {
      noteSaved = false;
      noteFailed = false;
      noteRequestId = makeId();
      updateCharCount();
      updateDirty();
    });
    titleInput?.addEventListener('input', () => {
      if (!noteSaved) noteRequestId = makeId();
    });

    function showFeedback(state, status, pct, detail) {
      if (!feedbackEl) return;
      feedbackEl.hidden = false;
      feedbackEl.dataset.state = state;
      if (statusEl) statusEl.textContent = status;
      if (percentEl) percentEl.textContent = pct === null ? '' : `${pct}%`;
      if (progressEl) {
        if (pct === null) progressEl.removeAttribute('value');
        else progressEl.value = pct;
      }
      if (detailEl) detailEl.textContent = detail;
    }

    function validateBeforeSend(targetEntries, bodyText) {
      if (!targetEntries.length && (!bodyText || noteSaved)) {
        return '请先选择要上传的图片、视频，或填写感想文字。';
      }
      if (Array.from(bodyText).length > limits.maxTextChars) {
        return `文字感想最多 ${limits.maxTextChars} 字，请精简后提交。`;
      }
      let imgs = 0;
      let vids = 0;
      let totalBytes = 0;
      for (const item of entries) {
        if (item.state === 'saved' || targetEntries.includes(item)) {
          totalBytes += item.file.size;
          if (item.kind === 'image') imgs++;
          if (item.kind === 'video') vids++;
        }
      }
      for (const item of targetEntries) {
        if (!item.kind) {
          return `不支持的文件格式：${item.file.name}（仅支持 JPG/PNG/WebP 图片、MP4/MOV/WebM 视频或 DOCX）`;
        }
        if (item.kind === 'image' && item.file.size > limits.maxImageMB * 1024 * 1024) {
          return `图片 ${item.file.name} 超过单张上限 ${limits.maxImageMB} MB。`;
        }
        if (item.kind === 'video' && item.file.size > limits.maxVideoMB * 1024 * 1024) {
          return `视频 ${item.file.name} 超过单段上限 ${limits.maxVideoMB} MB。`;
        }
        if (item.kind === 'doc' && item.file.size > maxDocMB * 1024 * 1024) {
          return `文档 ${item.file.name} 超过上限 ${maxDocMB} MB。`;
        }
      }
      if (imgs > limits.maxSubmitImages) {
        return `每次最多提交 ${limits.maxSubmitImages} 张图片。`;
      }
      if (vids > limits.maxSubmitVideos) {
        return `每次最多提交 ${limits.maxSubmitVideos} 段视频。`;
      }
      if (totalBytes > limits.maxSubmitMB * 1024 * 1024) {
        return `单次合计不能超过 ${limits.maxSubmitMB} MB。`;
      }
      return '';
    }

    function sendOneXHR(fd, requestId, label, onProgress) {
      return new Promise((resolve, reject) => {
        const xhr = new XMLHttpRequest();
        xhr.upload.addEventListener('progress', (event) => {
          if (event.lengthComputable && event.total > 0) {
            onProgress(Math.min(100, Math.floor((event.loaded / event.total) * 100)), `${label}：${formatBytes(event.loaded)} / ${formatBytes(event.total)}`);
          } else {
            onProgress(null, `${label}：已发送 ${formatBytes(event.loaded)}`);
          }
        });
        xhr.upload.addEventListener('load', () => {
          onProgress(100, `${label}：文件已传输完成，正在服务器保存…`);
        });
        xhr.addEventListener('load', () => {
          let payload = null;
          try { payload = JSON.parse(xhr.responseText); } catch { /* ignore */ }
          if (xhr.status >= 200 && xhr.status < 300 && payload?.ok === true) {
            resolve(payload);
            return;
          }
          reject(new Error(payload?.error || `上传未完成（状态 ${xhr.status}）`));
        });
        xhr.addEventListener('error', () => reject(new Error('网络连接中断，可重试（已保存项不会重复）')));
        xhr.addEventListener('abort', () => reject(new Error('上传已中止')));
        xhr.addEventListener('timeout', () => reject(new Error('上传等待超时，请重试')));
        try {
          xhr.open('POST', form.action);
          xhr.timeout = limits.timeoutMs;
          xhr.setRequestHeader('Accept', 'application/json');
          xhr.setRequestHeader('X-Upload-ID', requestId);
          xhr.send(fd);
        } catch {
          reject(new Error('无法发起上传请求'));
        }
      });
    }

    async function runQueue(onlyFailed) {
      if (busy) return;
      const bodyText = (bodyInput?.value || '').trim();
      const targetEntries = entries.filter((item) => (onlyFailed ? item.state === 'failed' : item.state !== 'saved'));
      const errMsg = validateBeforeSend(targetEntries, bodyText);
      if (errMsg) {
        showFeedback('error', '无法提交', 0, errMsg);
        return;
      }

      const student = studentIdInput?.value || '';
      const group = groupIdInput?.value || '';
      if (batchTarget && (batchTarget.student !== student || batchTarget.group !== group)) {
        showFeedback('error', '上传对象已变更', 0, '请切回原来的学生或小组后重试，避免把同一批作品传给不同对象。');
        return;
      }
      batchTarget = { student, group };
      const title = titleInput?.value;
      const autoDraft = autoDraftInput?.checked;
      const backfill = backfillInput?.checked;
      function makePayload(id) {
        const fd = new FormData();
        if (csrfInput) fd.append('csrf', csrfInput.value);
        fd.append('request_id', id);
        fd.append('batch_id', batchId);
        if (title) fd.append('title', title);
        if (autoDraft) fd.append('auto_draft', '1');
        if (student) fd.append('student_id', student);
        if (group) fd.append('group_id', group);
        if (backfill) fd.append('backfill_confirm', '1');
        return fd;
      }
      busy = true;
      const controls = [submitBtn, fileInput, studentIdInput, groupIdInput, titleInput, bodyInput,
        autoDraftInput, backfillInput, form.querySelector('#hl-student-filter'),
        (studentIdInput || groupIdInput) && document.getElementById('hl-group-lock')].filter((el) => el && !el.disabled);
      controls.forEach((el) => { el.disabled = true; });
      renderQueue();
      let redirectTarget = '';
      let failCount = 0;
      const totalQueueBytes = targetEntries.reduce((sum, x) => sum + (x.file.size || 0), 0);
      let completedBytes = 0;

      try {
        for (let i = 0; i < targetEntries.length; i++) {
          const item = targetEntries[i];
          const itemSize = item.file.size || 0;
          item.state = 'uploading';
          item.error = '';
          renderQueue();
          const fd = makePayload(item.requestId);
          fd.append('files', item.file);

          try {
            const resp = await sendOneXHR(fd, item.requestId, `第 ${i + 1}/${targetEntries.length} 个文件`, (pct, detail) => {
              const phase = pct === 100 ? '服务器保存中' : '传输中';
              let overallPct = pct;
              if (pct !== null && totalQueueBytes > 0) {
                const sentInThis = Math.round((itemSize * pct) / 100);
                overallPct = Math.min(100, Math.floor(((completedBytes + sentInThis) / totalQueueBytes) * 100));
              }
              showFeedback('uploading', `${phase}（${i + 1}/${targetEntries.length}）`, overallPct, detail);
            });
            item.state = 'saved';
            completedBytes += itemSize;
            if (resp.draft_warning) draftWarning = resp.draft_warning;
            if (resp.redirect) redirectTarget = resp.redirect;
          } catch (err) {
            item.state = 'failed';
            item.error = err.message || '上传失败';
            failCount++;
          }
          renderQueue();
        }

        if (bodyText && !noteSaved) {
          const fd = makePayload(noteRequestId);
          fd.append('body', bodyText);
          try {
            showFeedback('saving', '正在保存感想文字…', 100, '服务器保存中');
            const resp = await sendOneXHR(fd, noteRequestId, '感想记录', () => {});
            noteSaved = true;
            noteFailed = false;
            if (resp.draft_warning) draftWarning = resp.draft_warning;
            if (resp.redirect) redirectTarget = resp.redirect;
          } catch (err) {
            noteFailed = true;
            failCount++;
            showFeedback('error', '部分内容保存失败', 0, `感想文字保存失败：${err.message}；已保存的文件已保留，可直接重试。`);
          }
        }

        updateDirty();
        const savedCount = entries.filter((x) => x.state === 'saved').length + (noteSaved ? 1 : 0);
        if (entries.some((item) => item.state === 'pending')) {
          showFeedback('error', '仍有待上传文件', null, '请点击提交按钮上传剩余文件。' + draftWarning);
        } else if (failCount === 0 && draftWarning) {
          showFeedback('error', '素材已保存，部分未加入草稿', 100, draftWarning);
          batchTarget = null;
        } else if (failCount === 0) {
          dirty = false;
          showFeedback('done', '全部保存成功', 100, `共保存 ${savedCount} 项内容，正在刷新查看…`);
          window.location.assign(redirectTarget || window.location?.href || form.action);
        } else {
          showFeedback('error', '部分内容保存未完成', 0, `已保存 ${savedCount} 项，另有 ${failCount} 项失败；请点击“仅重试失败项”，已保存内容不会重复。`);
        }
      } finally {
        busy = false;
        controls.forEach((el) => { el.disabled = false; });
        updateDirty();
        renderQueue();
      }
    }

    form.addEventListener('submit', (event) => {
      event.preventDefault();
      if (!form.reportValidity()) return;
      runQueue(false);
    });
    retryBtn?.addEventListener('click', () => runQueue(true));

    return {
      isDirty: () => dirty,
      addFiles,
      runQueue,
    };
  }

  const controllers = [];
  document.querySelectorAll('form[data-hl-upload-form]').forEach((form) => {
    if (!window.XMLHttpRequest || !window.FormData) return;
    controllers.push(createUploadQueueController(form));
  });

  window.addEventListener('beforeunload', (event) => {
    if (controllers.some((c) => c.isDirty())) {
      event.preventDefault();
      event.returnValue = '';
    }
  });

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { makeId, fileKind, createUploadQueueController };
  }
})();
