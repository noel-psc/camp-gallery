type FileKind = 'image' | 'video' | 'doc';
type Formats = Record<string, FileKind>;
export type Limits = {
  formats: Formats;
  image: number;
  video: number;
  doc: number;
  maxFiles: number;
  maxTextChars: number;
  maxSubmitImages: number;
  maxSubmitVideos: number;
  maxSubmitMB: number;
  timeoutMs: number;
};
type Entry = { requestId: string; state: 'pending' | 'uploading' | 'failed' | 'saved'; error: string };
export type FileItem = Entry & { file: File; kind: FileKind | '' };
type Note = Entry & { body: string; length: number };
type Item = FileItem | Note;
type Target = { url: string; student: string; group: string };
type Submission = Target & { csrf: string; title: string; autoDraft: boolean; backfill: boolean };
export type Receipt = { ok: true; redirect?: string; draft_warning?: string };
export type Transfer = (url: string, data: FormData, timeout: number,
  progress: (percent: number | null, detail: string) => void) => Promise<Receipt>;
type Progress = { status: string; percent: number | null; detail: string };
export type Batch = {
  files: FileItem[];
  note: Note | null;
  target: Submission | null;
  progress: Progress | null;
  error: string;
  warning: string;
  retryAt: number;
  redirect: string;
};

export function makeId(crypto: Partial<Crypto> = globalThis.crypto) {
  return crypto?.randomUUID?.() || `collaborative-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

export function fileKind(name: string, formats: Formats) {
  const idx = name.lastIndexOf('.');
  return idx < 0 ? '' : formats[name.slice(idx).toLowerCase()] || '';
}

export function chars(value: string) {
  let count = 0;
  for (const _ of value.trim()) count++;
  return count;
}

export type Choice = { value: string; label: string; group: string };
export function lockedGroup(groups: Choice[], number: string) {
  return number ? groups.find(group => group.group === number)?.value || '' : '';
}

export function matchingStudents(students: Choice[], lock: string, selected: string, filter: string) {
  const term = filter.trim().toLowerCase();
  return students.filter(student => (!lock || student.group === lock || student.value === selected)
    && (!term || student.label.toLowerCase().includes(term)));
}

function pending(): Entry {
  return { requestId: makeId(), state: 'pending', error: '' };
}

function validate(limits: Limits, files: FileItem[], note: Note | null, retry = false) {
  if (note && (!retry || note.state === 'failed') && note.length > limits.maxTextChars) {
    return `最多写 ${limits.maxTextChars} 字，请删掉 ${note.length - limits.maxTextChars} 字再交。`;
  }
  let images = 0, videos = 0, bytes = 0, count = 0;
  for (const { file, kind, state } of files) {
    // The server counts earlier receipts against the same batch quota.
    if (retry && state === 'pending') continue;
    if (!kind) return `不支持 ${file.name} 的格式，请移除后换一个文件。`;
    if (!file.size) return `${file.name} 是空文件，请移除后重新选择。`;
    if (file.size > limits[kind] * 1024 * 1024) return `${file.name} 超过 ${limits[kind]} MB，请换一个小些的文件。`;
    if (kind === 'image') images++;
    if (kind === 'video') videos++;
    count++;
    bytes += file.size;
  }
  if (images > limits.maxSubmitImages) return `每次最多提交 ${limits.maxSubmitImages} 张图片，请分开交。`;
  if (videos > limits.maxSubmitVideos) return `每次最多提交 ${limits.maxSubmitVideos} 段视频，请分开交。`;
  if (count > limits.maxFiles) return `每次最多提交 ${limits.maxFiles} 个文件，请分开交。`;
  if (bytes > limits.maxSubmitMB * 1024 * 1024) return `文件加起来超过 ${limits.maxSubmitMB} MB，请分开交。`;
  return '';
}

function payload(target: Submission, batchId: string, item: Item) {
  const data = new FormData();
  data.append('csrf', target.csrf);
  data.append('request_id', item.requestId);
  data.append('batch_id', batchId);
  if (target.student) data.append('student_id', target.student);
  if (target.group) data.append('group_id', target.group);
  if (target.title) data.append('title', target.title);
  if (target.autoDraft) data.append('auto_draft', '1');
  if (target.backfill) data.append('backfill_confirm', '1');
  if ('file' in item) data.append('files', item.file);
  else data.append('body', item.body);
  return data;
}

function dirty({ files, note, progress }: Batch) {
  return !!progress || (!!note && note.state !== 'saved') || files.some(file => file.state !== 'saved');
}

function empty(): Batch {
  return { files: [], note: null, target: null, progress: null, error: '', warning: '', retryAt: 0, redirect: '' };
}

// One batch per native form. Both the recipient picker and the receipt read this
// snapshot, including when a different teacher upload tab is in the foreground.
export function createBatch(limits: Limits, transfer: Transfer): Queue {
  let state = empty();
  let batchId = '';
  const listeners = new Set<() => void>();

  function update(patch: Partial<Batch>) {
    state = { ...state, ...patch };
    listeners.forEach(notify => notify());
  }

  function edit(files: FileItem[], note: Note | null) {
    update({ files, note, error: validate(limits, files, note) });
  }

  function add(files: FileList | File[]) {
    if (state.progress || !files.length) return;
    if (state.target && !dirty(state)) state = empty();
    const next = state.files.slice();
    for (const file of files) next.push({ ...pending(), file, kind: fileKind(file.name, limits.formats) });
    edit(next, state.note);
  }

  function write(value: string) {
    const body = value.trim();
    if (state.progress || body === (state.note?.body || '')) return;
    if (state.target && !dirty(state)) state = empty();
    if (!body) return edit(state.files, null);
    const entry = state.note?.state === 'pending' ? state.note : pending();
    edit(state.files, { ...entry, body, length: chars(body) });
  }

  function remove(id: string) {
    if (state.progress) return;
    edit(state.files.filter(file => file.requestId !== id || file.state === 'saved'), state.note);
  }

  function mark(item: Item, next: Entry['state'], error = '') {
    if ('file' in item) {
      update({ files: state.files.map(file => file.requestId === item.requestId ? { ...item, state: next, error } : file) });
    } else {
      update({ note: { ...item, state: next, error } });
    }
  }

  async function run(input: Submission, retry: boolean) {
    if (state.progress || state.retryAt > Date.now()) return;
    const error = validate(limits, state.files, state.note, retry);
    if (error) return update({ error });
    const include = (item: Item) => retry ? item.state === 'failed' : item.state !== 'saved';
    const items: Item[] = state.files.filter(include);
    if (state.note && include(state.note)) items.push(state.note);
    if (!items.length) return update({ error: '请先选择文件或填写感想。' });
    const target = state.target || input;
    if (target.url !== input.url || target.student !== input.student || target.group !== input.group) {
      return update({ error: '本批作品的提交对象已变更，请恢复原来的选择后重试。' });
    }
    if (!state.target) batchId = makeId();
    const total = items.reduce((sum, item) => sum + ('file' in item ? item.file.size : 0), 0);
    let completed = 0;
    let redirect = state.redirect;
    let warning = state.warning;
    let retryAt = 0;
    for (const [index, item] of items.entries()) {
      if (retryAt) {
        mark(item, 'failed', '等待重试');
        continue;
      }
      const status = `正在提交第 ${index + 1} 项，共 ${items.length} 项`;
      const label = 'file' in item ? item.file.name : '文字感想';
      const size = 'file' in item ? item.file.size : 0;
      update({ target, error: '', progress: { status, detail: label, percent: null } });
      mark(item, 'uploading');
      try {
        const response = await transfer(target.url, payload(target, batchId, item), limits.timeoutMs, (pct, detail) => {
          const percent = pct === null || !total ? pct : Math.floor((completed * 100 + size * pct) / total);
          update({ progress: { status, percent, detail: `${label}：${detail}` } });
        });
        completed += size;
        if (response.draft_warning) warning = response.draft_warning;
        if (response.redirect) redirect = response.redirect;
        mark(item, 'saved');
      } catch (err) {
        if (err instanceof Error && 'retryAfter' in err && typeof err.retryAfter === 'number') {
          retryAt = Date.now() + err.retryAfter * 1000;
        }
        mark(item, 'failed', err instanceof Error ? err.message : '上传未完成，请重试。');
      }
    }
    update({ progress: null, warning, retryAt, redirect, error: validate(limits, state.files, state.note) });
    if (!dirty(state) && !warning) return redirect;
  }

  return {
    add, write, remove, run,
    snapshot: () => state,
    isDirty: () => dirty(state),
    pinned: () => dirty(state) ? state.target : null,
    subscribe(notify: () => void) {
      listeners.add(notify);
      return () => { listeners.delete(notify); };
    },
  };
}

export interface Queue {
  add(files: FileList | File[]): void;
  write(value: string): void;
  remove(id: string): void;
  run(input: Submission, retry: boolean): Promise<string | void>;
  snapshot(): Batch;
  isDirty(): boolean;
  pinned(): Submission | null;
  subscribe(notify: () => void): () => void;
}
