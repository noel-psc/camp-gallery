import { memo, useEffect, useLayoutEffect, useState, useSyncExternalStore } from 'react';
import { createPortal } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { createBatch, lockedGroup, matchingStudents, type Batch, type Choice, type FileItem, type Limits, type Queue } from './camp-upload-queue';
import { formatBytes, transfer } from './camp-upload-transport';
import { mountWorks } from './camp-works';

const queues = new Map<string, Queue>();
function hasUnsent() {
  for (const queue of queues.values()) if (queue.isDirty()) return true;
  return false;
}

function initialLock() {
  const lock = document.querySelector<HTMLSelectElement>('#collaborative-group-lock');
  if (lock?.value) return lock.value;
  const campaign = document.querySelector<HTMLElement>('[data-upload-limits]')!.dataset.campaign;
  try {
    const stored = localStorage.getItem(`collaborative_locked_group_${campaign}`);
    if (!stored) return '';
    const groups = document.querySelectorAll<HTMLOptionElement>('[data-collaborative-group-select] option');
    for (const option of groups) if (option.dataset.groupNo === stored) return stored;
    return '';
  } catch {
    return ''; // Storage can be disabled on a shared device.
  }
}

type PickerProps = {
  queue: Queue;
  address: HTMLElement;
  mode: 'student' | 'group' | 'station';
  choices: Choice[];
  initial: string;
  focused: boolean;
};

function Picker({ queue, address, mode, choices, initial, focused }: PickerProps) {
  const student = mode === 'student';
  const station = mode === 'station';
  const pinned = useSyncExternalStore(queue.subscribe, queue.pinned);
  const [lock, setLock] = useState(() => station ? '' : initialLock());
  const [filter, setFilter] = useState('');
  const [explicit, setExplicit] = useState<string | null>(initial || null);
  useEffect(() => {
    if (station) return;
    function change(event: Event) {
      setLock((event as CustomEvent<string>).detail);
      setExplicit(current => current || null);
    }
    window.addEventListener('camp:group-lock', change);
    return () => window.removeEventListener('camp:group-lock', change);
  }, [station]);
  const value = pinned ? (student ? pinned.student : pinned.group) : explicit ?? (mode === 'group' ? lockedGroup(choices, lock) : '');
  const options = student ? matchingStudents(choices, lock, value, filter) : choices;
  const selected = options.find(option => option.value === value);
  const id = student ? 'collaborative-student-select' : 'collaborative-target-group';
  return <>
    {student && <label className="camp-search">查找学生
      <input id="collaborative-student-filter" type="search" autoComplete="off" disabled={!!pinned}
        placeholder="姓名、编号、班级或组名" value={filter} onChange={event => {
          const term = event.target.value;
          setFilter(term);
          if (selected && !selected.label.toLowerCase().includes(term.trim().toLowerCase())) setExplicit(null);
        }} />
    </label>}
    <label htmlFor={id}>{station ? '提交站点' : student ? '替谁交？' : '交到哪一组？'}</label>
    <select id={id} name={student ? 'student_id' : 'group_id'} autoFocus={focused} required disabled={!!pinned}
      autoComplete={station ? 'off' : undefined} data-collaborative-group-select={student ? undefined : ''} value={selected?.value || ''}
      onChange={event => setExplicit(event.target.value)}>
      <option value="">{station ? '请选择站点' : student ? '请选择学生' : '请选择小组'}</option>
      {options.map(option => <option key={option.value} value={option.value} data-group-no={option.group}>{option.label}</option>)}
    </select>
    {student && <p role="status">{!options.length ? `没找到学生，请换个关键词${lock ? '或取消锁组' : ''}。`
      : filter || lock ? `可选 ${options.length} 人` : ''}</p>}
    {createPortal(selected && <p>
      {lock && selected.group !== lock && <>当前锁定第{lock}组，本次仍按所选对象提交。<br /></>}
      {station ? '提交到 ' : pinned ? '本次提交给：' : '交给：'}<strong>{selected.label}</strong>
    </p>, address)}
  </>;
}

function ModeLink({ label, id, current, queue }: { label: string; id: string; current: boolean; queue: Queue }) {
  const unsent = useSyncExternalStore(queue.subscribe, queue.isDirty);
  return <a href={`#${id}`} aria-current={current ? 'location' : undefined}>{label}{unsent && !current && <small>未交完</small>}</a>;
}

function Modes({ links }: { links: { id: string; label: string }[] }) {
  const [hash, setHash] = useState(location.hash);
  useEffect(() => {
    function change() {
      document.querySelectorAll<HTMLVideoElement>('.camp-proxy [data-upload-files] video').forEach(video => video.pause());
      setHash(location.hash);
    }
    window.addEventListener('hashchange', change);
    return () => window.removeEventListener('hashchange', change);
  }, []);
  const current = links.find(link => `#${link.id}` === hash) || links[0];
  return links.map(link => <ModeLink key={link.id} {...link} current={current === link} queue={queues.get(link.id)!} />);
}

function WriteNote({ field }: { field: HTMLTextAreaElement }) {
  const [open, setOpen] = useState(() => !!field.value || document.activeElement === field);
  const area = field.parentElement!;
  useLayoutEffect(() => {
    area.hidden = !open;
    if (open && !field.value) field.focus();
  }, [area, field, open]);
  return <button type="button" data-collaborative-write="" aria-controls={area.id} aria-expanded={open}
    onClick={() => open ? field.focus() : setOpen(true)}>写感想</button>;
}

function LocalPreview({ file, video }: { file: File; video: boolean }) {
  const [url, setURL] = useState('');
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (failed) return;
    const src = URL.createObjectURL(file);
    setURL(src);
    return () => URL.revokeObjectURL(src);
  }, [file, failed]);
  if (failed) return <p role="status">{video ? '这里播不了这段视频。请先在设备上打开，确认后再交。' : '这里看不到这张图片，请确认选对了文件。'}</p>;
  if (!url) return null;
  if (video) return <video src={url} controls playsInline preload="metadata" aria-label={`预览视频：${file.name}`}
    onLoadedMetadata={event => { if (!event.currentTarget.videoWidth) setFailed(true); }} onError={() => setFailed(true)} />;
  return <img className="collaborative-preview-thumb" src={url} alt="" onError={() => setFailed(true)} />;
}

const FilePreview = memo(function FilePreview({ item, limits, queue, busy }: {
  item: FileItem; limits: Limits; queue: Queue; busy: boolean;
}) {
  const { file, kind, state } = item;
  const preview = state !== 'saved' && (kind === 'image' || kind === 'video') && file.size > 0 && file.size <= limits[kind] * 1024 * 1024;
  const label = { saved: '已保存', failed: item.error, uploading: '上传中', pending: '还没交' }[state];
  return <li className="collaborative-preview-item" data-state={state}>
    {preview && <LocalPreview file={file} video={kind === 'video'} />}
    <span>{file.name} <small>{formatBytes(file.size)}</small><br />{label}</span>
    {state !== 'saved' && !busy && <button type="button" aria-label={`移除 ${file.name}`}
      className="collaborative-btn collaborative-btn-soft" onClick={event => {
        const row = event.currentTarget.closest('li')!;
        const next = row.nextElementSibling?.querySelector('button') || row.previousElementSibling?.querySelector('button');
        const picker = event.currentTarget.form!.querySelector<HTMLInputElement>('input[type=file][multiple]')!;
        queue.remove(item.requestId);
        (next || picker).focus();
      }}>移除</button>}
  </li>;
});

function receipt(batch: Batch, student: boolean) {
  const { files, note, progress, error, warning } = batch;
  if (progress) return { ...progress, state: 'uploading', retry: '' };
  let saved = Number(note?.state === 'saved');
  let missing = Number(note?.state === 'failed');
  let pending = note?.state === 'pending';
  let failed: FileItem | undefined;
  for (const file of files) {
    if (file.state === 'saved') saved++;
    if (file.state === 'pending') pending = true;
    if (file.state === 'failed') {
      missing++;
      failed ??= file;
    }
  }
  let status = '', detail = error, retry = '';
  if (missing) {
    const photos = student && !note && files.every(item => item.kind === 'image');
    const noun = photos ? '张' : '项';
    const received = student ? '老师已收到' : '已保存';
    status = `${saved ? `${received} ${saved} ${noun}，还有 ` : ''}${missing} ${noun}没传上去`;
    const failure = failed ? `${failed.file.name}：${failed.error}` : `文字感想：${note!.error}`;
    detail = `${failure}${saved ? ' 已保存的不用再传。' : ''}${pending ? ' 新加的内容请稍后单独交。' : ''}${error}`;
    retry = !student ? '仅重试失败项' : photos && missing === 1 ? '重传这张'
      : !failed ? '重传感想' : `重传没交上的 ${missing} 项`;
  } else if (error) {
    status = '无法提交';
  } else if (saved && pending) {
    status = `已保存 ${saved} 项`;
    detail = '还有新加的内容，请再提交一次。';
  } else if (saved) {
    status = warning ? '素材已保存，部分未加入草稿' : student ? '老师已收到' : `已保存 ${saved} 项`;
  }
  return { status, detail: detail + warning, retry, state: missing || error || warning ? 'error' : 'done', percent: null };
}

function Submit({ form, queue, limits, label }: { form: HTMLFormElement; queue: Queue; limits: Limits; label: string }) {
  const batch = useSyncExternalStore(queue.subscribe, queue.snapshot);
  const [fields] = useState(() => ({
    inputs: form.querySelector('fieldset')!,
    title: form.querySelector<HTMLInputElement>('[name=title]')!,
    body: form.querySelector<HTMLTextAreaElement>('[name=body]')!,
    draft: form.querySelector<HTMLInputElement>('[name=auto_draft]'),
    confirm: form.querySelector<HTMLInputElement>('[name=backfill_confirm]'),
    actions: form.querySelector<HTMLElement>('.collaborative-space-actions'),
    count: form.querySelector<HTMLElement>('[data-collaborative-char-count]')!,
    preview: form.querySelector<HTMLElement>('[data-upload-files]')!,
  }));
  const busy = !!batch.progress;
  const pinned = !!queue.pinned();
  const feedback = receipt(batch, !!fields.actions);
  const [waiting, setWaiting] = useState(false);
  useEffect(() => {
    const ms = batch.retryAt - Date.now();
    if (ms <= 0) {
      setWaiting(false);
      return;
    }
    setWaiting(true);
    const timer = window.setTimeout(() => setWaiting(false), ms);
    return () => window.clearTimeout(timer);
  }, [batch.retryAt]);
  useLayoutEffect(() => {
    fields.inputs.disabled = busy;
    fields.title.readOnly = pinned;
    if (fields.draft) fields.draft.disabled = pinned;
    if (fields.confirm) fields.confirm.disabled = pinned;
  }, [fields, busy, pinned]);
  useLayoutEffect(() => {
    if (batch.note?.state === 'saved') fields.body.value = '';
  }, [fields, batch.note]);
  useLayoutEffect(() => {
    const pickers = form.querySelectorAll<HTMLInputElement>('input[type=file]');
    const write = () => queue.write(fields.body.value);
    function read(input: HTMLInputElement) {
      if (!input.files?.length) return;
      queue.add(input.files);
      input.value = '';
    }
    const pick = (event: Event) => read(event.currentTarget as HTMLInputElement);
    async function submit(event: SubmitEvent) {
      event.preventDefault();
      fields.preview.querySelectorAll('video').forEach(video => video.pause());
      const value = (name: string) => form.querySelector<HTMLInputElement | HTMLSelectElement>(`[name=${name}]`)?.value || '';
      const current = queue.snapshot();
      const retry = current.note?.state === 'failed' || current.files.some(file => file.state === 'failed');
      const redirect = await queue.run({
        url: form.action, csrf: value('csrf'), student: value('student_id'), group: value('group_id'),
        title: fields.title.value, autoDraft: !!fields.draft?.checked, backfill: !!fields.confirm?.checked,
      }, retry);
      if (typeof redirect === 'string' && !hasUnsent()) location.assign(redirect || location.href);
    }
    // Preserve photos and writing entered before the JavaScript finished loading.
    write();
    pickers.forEach(input => { read(input); input.addEventListener('change', pick); });
    fields.body.addEventListener('input', write);
    form.addEventListener('submit', submit);
    form.dataset.enhanced = '';
    return () => {
      pickers.forEach(input => input.removeEventListener('change', pick));
      fields.body.removeEventListener('input', write);
      form.removeEventListener('submit', submit);
      delete form.dataset.enhanced;
    };
  }, [form, queue, fields]);
  const photos = fields.actions && batch.files.length && !batch.note && batch.files.every(file => file.kind === 'image');
  return <>
    {fields.actions && createPortal(<WriteNote field={fields.body} />, fields.actions)}
    {createPortal(<>{batch.note?.state === 'saved' ? '感想已保存' : `${batch.note?.length || 0} / ${limits.maxTextChars} 字`}</>, fields.count)}
    {createPortal(<ul hidden={!batch.files.length} className="collaborative-preview-list" data-collaborative-preview-list="" aria-label="已选择的文件">
      {batch.files.map(item => <FilePreview key={item.requestId} item={item} limits={limits} queue={queue} busy={busy} />)}
    </ul>, fields.preview)}
    <div role="status" aria-atomic="true" className="collaborative-progress-box" data-collaborative-feedback=""
      hidden={!feedback.status} data-state={feedback.state}>
      <strong data-collaborative-status="">{feedback.status}</strong>
      <span data-collaborative-percent="">{feedback.percent !== null && `${feedback.percent}%`}</span>
      {busy && <progress max={100} value={feedback.percent ?? undefined} aria-label="上传进度" />}
      <p data-collaborative-detail="">{feedback.detail}</p>
    </div>
    {batch.redirect && !queue.isDirty() ? <a className="collaborative-btn" href={batch.redirect}>查看作品</a>
      : <button className="collaborative-btn" type="submit" disabled={busy || waiting}
        data-collaborative-retry-failed={feedback.retry ? '' : undefined}>
        {busy ? '正在提交…' : waiting ? '请稍候再试' : feedback.retry || (photos ? '交照片' : label)}
      </button>}
  </>;
}

function mountUploads(root: HTMLElement) {
  const data = root.dataset;
  const limits: Limits = {
    formats: JSON.parse(data.formats!), maxFiles: Number(data.maxFiles), image: Number(data.maxImageMb),
    video: Number(data.maxVideoMb), doc: Number(data.maxDocMb), maxTextChars: Number(data.maxTextChars),
    maxSubmitImages: Number(data.maxSubmitImages), maxSubmitVideos: Number(data.maxSubmitVideos),
    maxSubmitMB: Number(data.maxSubmitMb), timeoutMs: Number(data.timeoutMs),
  };
  document.querySelectorAll<HTMLFormElement>('form[data-collaborative-upload-form]').forEach(form => {
    const queue = createBatch(limits, transfer);
    queues.set(form.parentElement!.id, queue);
    const submit = form.querySelector<HTMLButtonElement>('button[type=submit]')!;
    if (submit.disabled) return;
    const select = form.querySelector<HTMLSelectElement>('[data-upload-picker] select');
    if (select) {
      const choices = Array.from(select.options).slice(1).map(option => ({
        value: option.value, label: option.textContent!, group: option.dataset.groupNo!,
      }));
      createRoot(select.parentElement!).render(<Picker queue={queue} address={form.querySelector<HTMLElement>('[data-upload-address]')!}
        mode={data.stationUpload !== undefined ? 'station' : select.name === 'student_id' ? 'student' : 'group'}
        choices={choices} initial={select.value} focused={document.activeElement === select} />);
    }
    createRoot(submit.parentElement!).render(<Submit form={form} queue={queue} label={submit.textContent!} limits={limits} />);
  });
  const nav = root.querySelector<HTMLElement>('[data-upload-modes]');
  if (nav) {
    const links = Array.from(nav.querySelectorAll('a'), link => ({ id: link.hash.slice(1), label: link.textContent! }));
    createRoot(nav).render(<Modes links={links} />);
  }
  window.addEventListener('beforeunload', event => {
    if (!hasUnsent()) return;
    event.preventDefault();
    event.returnValue = true;
  });
}

const uploads = document.querySelector<HTMLElement>('[data-upload-limits]');
if (uploads && 'XMLHttpRequest' in window && 'FormData' in window) mountUploads(uploads);
const works = document.querySelector<HTMLElement>('.collaborative-space-works');
if (works) mountWorks(works);
