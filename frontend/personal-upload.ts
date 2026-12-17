import type { Transfer } from './camp-upload-queue';
import { fingerprint, partHashes } from './chunks.ts';

export type Limits = { formats: string[]; maxFiles: number; maxChars: number; maxUploadMB: number; timeoutMs: number };
type Source = 'work-files' | 'work-camera' | 'work-documents';
type Item = { key: number; state: 'pending' | 'sending' | 'saved' | 'failed'; error: string };
export type Selection = Item & { source: Source; file: File };
type Article = Item & { body: string; length: number };
type Work = Selection | Article;
type Progress = { label: string; index: number; total: number; percent: number | null; detail: string };
export type Submission = {
  files: Selection[];
  article: Article | null;
  progress: Progress | null;
  error: string;
  retryAt: number;
  complete: boolean;
};
type Destination = { url: string; csrf: string; requestId: string; registeredNumber?: string };
type Fields = { title: string; number: string };
export type PersonalQueue = {
  choose(source: Source, files: FileList | File[]): void;
  drop(files: FileList | File[]): void;
  remove(key: number): void;
  write(value: string): void;
  submit(fields: Fields, only?: number): Promise<string | undefined>;
  snapshot(): Submission;
  subscribe(notify: () => void): () => void;
};

export function mediaKind(file: File) {
  if (/\.(png|jpe?g|gif|webp)$/i.test(file.name)) return 'photo';
  if (/\.(mp4|webm|mov)$/i.test(file.name)) return 'video';
  return 'document';
}

export function summary({ files, article }: Submission) {
  let saved = 0, failed = 0;
  let photos = !article && files.length > 0;
  for (const file of files) {
    if (file.state === 'saved') saved++;
    if (file.state === 'failed') failed++;
    if (photos && mediaKind(file.file) !== 'photo') photos = false;
  }
  if (article?.state === 'saved') saved++;
  if (article?.state === 'failed') failed++;
  const remaining = files.length + Number(!!article) - saved;
  const unit = photos ? '张' : '件';
  const received = saved ? `交了 ${saved} ${unit}，` : '';
  const status = failed ? `${received}还有 ${failed} ${unit}没传上去${failed < remaining ? `，${remaining - failed} ${unit}还没交` : ''}`
    : saved ? `老师已收到 ${saved} ${unit}` : '';
  const action = remaining && failed === remaining ? photos && failed === 1 ? '重传这张'
    : article?.state === 'failed' && failed === 1 ? '重传文章' : `重传没交上的 ${failed} ${unit}`
    : saved && remaining ? `交剩下的 ${remaining} ${unit}` : photos ? '交照片' : !files.length && article ? '交文章' : '交作品';
  return { saved, remaining, failed, status, action };
}

function validate({ maxFiles, maxChars, maxUploadMB, formats }: Limits, files: Selection[], article: Article | null) {
  if (article && article.length > maxChars) return `文章最多 ${maxChars} 字，请删掉 ${article.length - maxChars} 字再交。`;
  let bytes = 0, count = 0;
  for (const { file, state } of files) {
    if (state === 'saved') continue;
    count++;
    bytes += file.size;
    const name = file.name.toLowerCase();
    if (!formats.some(ext => name.endsWith(ext))) return `暂不支持「${file.name}」，请移除后改选图片、视频或 DOCX 文章。`;
    if (!file.size) return `「${file.name}」是空文件，请移除后重新选择。`;
  }
  if (count > maxFiles || bytes > maxUploadMB * 1024 * 1024) {
    return `请分开交：每次最多 ${maxFiles} 个文件，合计不超过 ${maxUploadMB} MB。`;
  }
  return '';
}

// The individual endpoint commits each request atomically. Give each work its
// own receipt so a lost response can be retried without resending its siblings.
export function createSubmission(destination: Destination, limits: Limits, transfer: Transfer): PersonalQueue {
  let state: Submission = { files: [], article: null, progress: null, error: '', retryAt: 0, complete: false };
  let next = 0;
  const listeners = new Set<() => void>();
  const receipts = new Map<number, Fields & { id: string }>();
  let batch: { storage: Storage; key: string; until: number; fields: Fields } | undefined;
  const locked = () => !!state.progress || state.complete;
  const item = (): Item => ({ key: ++next, state: 'pending', error: '' });

  function update(patch: Partial<Submission>) {
    state = { ...state, ...patch };
    listeners.forEach(notify => notify());
  }

  function forgetBatch() {
    if (!batch) return;
    try { batch.storage.removeItem(batch.key); } catch { /* Storage may have been disabled. */ }
    batch = undefined;
  }

  // Keep only opaque request IDs until the whole batch is acknowledged.
  // null means confirmed, an empty string means the work hasn't been sent yet.
  function checkpoint() {
    if (!batch) return;
    const { fields } = batch;
    const id = (work: Work) => {
      if (work.state === 'saved') return null;
      const receipt = receipts.get(work.key);
      return receipt?.title === fields.title && receipt.number === fields.number ? receipt.id : '';
    };
    const ids = state.files.map(id);
    if (state.article) ids.push(id(state.article));
    if (ids.every(value => value === null)) return forgetBatch();
    try {
      batch.storage.setItem(batch.key, JSON.stringify({ until: batch.until, ids }));
    } catch { forgetBatch(); }
  }

  async function resume(storage: Storage, fields: Fields) {
    const { files, article } = state;
    const total = files.length + Number(!!article);
    const manifest = [];
    for (const [index, { file }] of files.entries()) {
      const hashes = await partHashes(file, (_, __, detail) => {
        update({ progress: { index: index + 1, total, label: file.name, percent: null, detail } });
      });
      manifest.push([file.name, file.size, hashes]);
    }
    const number = fields.number || destination.registeredNumber || '';
    const key = 'camp-personal:' + await fingerprint([destination.url, number, fields.title, manifest, article?.body]);
    if (batch?.key !== key) forgetBatch();
    batch = { storage, key, fields, until: Date.now() + 86400000 };
    let previous: { until: number; ids: (string | null)[] } | null;
    try { previous = JSON.parse(storage.getItem(key) || 'null'); } catch { return; }
    if (!previous || previous.until <= Date.now() || !Array.isArray(previous.ids) || previous.ids.length !== total) return;
    batch.until = previous.until;
    const { ids } = previous;
    function restore<T extends Work>(work: T, index: number): T {
      if (work.state === 'saved') return work;
      const id = ids[index];
      if (id === null) return { ...work, state: 'saved', error: '' };
      if (id) receipts.set(work.key, { ...fields, id });
      return work;
    }
    update({ files: files.map(restore), article: article && restore(article, files.length) });
  }

  function edit(files: Selection[], article: Article | null) {
    update({ files, article, error: validate(limits, files, article) });
    if (batch && !summary(state).remaining) forgetBatch();
  }

  function choose(source: Source, files: FileList | File[]) {
    if (locked()) return;
    const keep = state.files.filter(entry => {
      if (source === 'work-camera' || entry.source !== source || entry.state === 'saved') return true;
      receipts.delete(entry.key);
      return false;
    });
    for (const file of files) keep.push({ ...item(), source, file });
    edit(keep, state.article);
  }

  function drop(files: FileList | File[]) {
    if (!files.length || locked()) return;
    const next = state.files.slice();
    for (const file of files) {
      const source = /\.docx$/i.test(file.name) ? 'work-documents' : 'work-files';
      next.push({ ...item(), source, file });
    }
    edit(next, state.article);
  }

  function write(value: string) {
    const previous = state.article;
    if (locked() || previous?.state === 'saved') return;
    const body = value.trim();
    if (body === (previous?.body || '')) return;
    if (previous) receipts.delete(previous.key);
    let length = 0;
    for (const _ of body) length++;
    edit(state.files, body ? { ...item(), body, length } : null);
  }

  function remove(key: number) {
    if (locked()) return;
    receipts.delete(key);
    edit(state.files.filter(file => file.key !== key || file.state === 'saved'), state.article);
  }

  function payload(work: Work, fields: Fields) {
    let receipt = receipts.get(work.key);
    if (!receipt || receipt.title !== fields.title || receipt.number !== fields.number) {
      receipt = { ...fields, id: `${destination.requestId}-${++next}` };
      receipts.set(work.key, receipt);
    }
    const data = new FormData();
    data.append('csrf', destination.csrf);
    data.append('request_id', receipt.id);
    if (fields.number) data.append('student_number', fields.number);
    data.append('title', fields.title);
    if ('file' in work) data.append('files', work.file);
    else data.append('article', work.body);
    return data;
  }

  function mark(work: Work, status: Item['state'], error = '') {
    if ('file' in work) {
      update({ files: state.files.map(file => file.key === work.key ? { ...file, state: status, error } : file) });
    } else {
      update({ article: { ...work, state: status, error } });
    }
  }

  async function submit(fields: Fields, only?: number) {
    if (locked() || state.retryAt > Date.now()) return;
    const include = (work: Work) => work.state !== 'saved' && (only === undefined || work.key === only);
    let files = state.files.filter(include);
    let article = state.article && include(state.article) ? state.article : null;
    const error = validate(limits, files, article);
    if (error || (!files.length && !article)) {
      update({ error: error || '请先选文件或写文章。' });
      return;
    }
    if (typeof window !== 'undefined' && window.crypto?.subtle && typeof window.Blob?.prototype.arrayBuffer === 'function') {
      const label = files[0]?.file.name || '文章正文';
      update({ error: '', progress: { label, index: 1, total: files.length + Number(!!article), percent: null, detail: '正在核对作品…' } });
      try {
        await resume(window.localStorage, fields);
      } catch {
        // Storage may be blocked or a selected file unavailable. The normal
        // transfer still reports failures per work and keeps same-page retries.
        forgetBatch();
      }
      files = state.files.filter(include);
      article = state.article && include(state.article) ? state.article : null;
    }
    const works: Work[] = files;
    if (article) works.push(article);
    let retryAt = 0;
    for (const [index, work] of works.entries()) {
      if (retryAt) {
        mark(work, 'failed', '等一会儿再传。');
        continue;
      }
      const label = 'file' in work ? work.file.name : '文章正文';
      const progress = { label, index: index + 1, total: works.length };
      update({ error: '', progress: { ...progress, percent: null, detail: '正在连接…' } });
      mark(work, 'sending');
      try {
        const data = payload(work, fields);
        checkpoint();
        await transfer(destination.url, data, limits.timeoutMs, (percent, detail) => {
          update({ progress: { ...progress, percent, detail } });
        });
        receipts.delete(work.key);
        mark(work, 'saved');
        checkpoint();
      } catch (err) {
        if (err instanceof Error && 'retryAfter' in err && typeof err.retryAfter === 'number') {
          retryAt = Date.now() + err.retryAfter * 1000;
        }
        const message = err instanceof Error && !(err instanceof DOMException) ? err.message : '无法连接服务器，请检查网络后重试。';
        mark(work, 'failed', message);
      }
    }
    const complete = !summary(state).remaining;
    update({ complete, progress: null, retryAt, error: validate(limits, state.files, state.article) });
    if (complete) return destination.url;
  }

  return {
    choose, drop, remove, write, submit,
    snapshot: () => state,
    subscribe(notify: () => void) {
      listeners.add(notify);
      return () => { listeners.delete(notify); };
    },
  };
}
