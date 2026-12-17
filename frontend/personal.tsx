import { memo, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from 'react';
import { createPortal } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { formatBytes, transfer } from './camp-upload-transport';
import { createSubmission, mediaKind, summary, type PersonalQueue, type Selection } from './personal-upload';

const Preview = memo(function Preview({ file }: { file: File }) {
  const [url, setURL] = useState('');
  const [expanded, setExpanded] = useState(false);
  const [failed, setFailed] = useState(false);
  const kind = mediaKind(file);
  useEffect(() => {
    if (failed || !file.size || kind === 'document') return;
    const src = URL.createObjectURL(file);
    setURL(src);
    return () => URL.revokeObjectURL(src);
  }, [file, kind, failed]);
  if (failed) return <p role="status" className="personal-preview-hint">{kind === 'video'
    ? '这里播不了这段视频。请先在设备上打开，确认后再交。' : '这里看不到这张图片，请确认选对了文件。'}</p>;
  if (!url) return null;
  if (kind === 'video') return <video src={url} controls preload="metadata" playsInline aria-label={`预览视频：${file.name}`}
    onLoadedMetadata={event => { if (!event.currentTarget.videoWidth) setFailed(true); }} onError={() => setFailed(true)} />;
  return <button type="button" className="personal-preview" aria-expanded={expanded}
    aria-label={`${expanded ? '缩小' : '放大'}预览：${file.name}`} onClick={() => setExpanded(!expanded)}>
    <img loading="lazy" src={url} alt="" onError={() => setFailed(true)} />
  </button>;
});

function SelectionSummary({ files, source }: { files: Selection[]; source: Selection['source'] }) {
  const selected = files.filter(file => file.source === source && file.state !== 'saved');
  if (!selected.length) return null;
  const size = selected.reduce((sum, item) => sum + item.file.size, 0);
  return <>已选 {selected.length} 个文件，{formatBytes(size)}
    <span className="sr-only">，{selected[0].file.name}{selected.length > 1 && '等'}</span>
    {selected.every(item => item.state === 'pending') && '，尚未上传'}
  </>;
}

const Selections = memo(function Selections({ files, queue, busy, waiting, multiple }: {
  files: Selection[]; queue: PersonalQueue; busy: boolean; waiting: boolean; multiple: boolean;
}) {
  return <ul id="selected-files" aria-label="已选择的文件" hidden={!files.length}>
    {files.map(item => <li key={item.key} data-state={item.state}>
      {item.state !== 'saved' && <Preview file={item.file} />}
      <div className="personal-file">
        <strong>{item.file.name}</strong> <small>{formatBytes(item.file.size)}</small>
        {item.state === 'failed' && <p>{item.error}</p>}
        {item.state === 'saved' && <p>老师已收到</p>}
        {item.state === 'sending' && <p>正在交…</p>}
      </div>
      {item.state !== 'saved' && <div className="personal-actions">
        {item.state === 'failed' && multiple && <button type="submit" disabled={busy || waiting}
          name="retry" value={item.key} className="button button-soft" aria-label={`重传 ${item.file.name}`}>
          {mediaKind(item.file) === 'photo' ? '重传这张' : '重传这件'}
        </button>}
        <button type="button" className="text-button" disabled={busy} aria-label={`移除 ${item.file.name}`}
          onClick={event => {
            const row = event.currentTarget.closest('li')!;
            const nearby = row.nextElementSibling || row.previousElementSibling;
            const picker = document.getElementById(item.source) as HTMLInputElement;
            picker.value = '';
            queue.remove(item.key);
            (nearby?.querySelector<HTMLButtonElement>('button.text-button') || picker).focus();
          }}>移除</button>
      </div>}
    </li>)}
  </ul>;
});

function Submit({ form, queue }: { form: HTMLFormElement; queue: PersonalQueue }) {
  const state = useSyncExternalStore(queue.subscribe, queue.snapshot);
  const { files, article, progress, complete, error, retryAt } = state;
  const { saved, remaining, status, failed, action } = summary(state);
  const [fields] = useState(() => ({
    inputs: form.querySelector('fieldset')!,
    title: form.querySelector<HTMLInputElement>('#work-title')!,
    number: form.querySelector<HTMLInputElement>('#student-number'),
    article: form.querySelector<HTMLTextAreaElement>('#article-text')!,
    pickers: Array.from(form.querySelectorAll<HTMLInputElement>('input[type=file]')),
    zone: form.querySelector<HTMLElement>('.personal-pickers')!,
    list: form.querySelector<HTMLElement>('#personal-selection')!,
    count: form.querySelector<HTMLElement>('#article-hint')!,
  }));
  const feedback = useRef<HTMLDivElement>(null);
  const busy = !!progress || complete;
  const [waiting, setWaiting] = useState(false);
  useEffect(() => {
    const delay = retryAt - Date.now();
    if (delay <= 0) return;
    setWaiting(true);
    const timer = window.setTimeout(() => setWaiting(false), delay);
    return () => window.clearTimeout(timer);
  }, [retryAt]);
  useLayoutEffect(() => {
    fields.inputs.disabled = busy;
    if (fields.number) fields.number.readOnly = saved > 0;
    fields.article.readOnly = article?.state === 'saved';
    if (busy) form.setAttribute('aria-busy', 'true');
    else form.removeAttribute('aria-busy');
  }, [fields, form, saved, busy, article?.state]);
  useLayoutEffect(() => {
    if (busy || failed) feedback.current?.scrollIntoView({ block: 'nearest' });
  }, [busy, failed]);
  useLayoutEffect(() => {
    const write = () => queue.write(fields.article.value);
    function read(input: HTMLInputElement) {
      if (!input.files) return;
      queue.choose(input.id as Selection['source'], input.files);
      if (input.id === 'work-camera') input.value = '';
    }
    const pick = (event: Event) => read(event.currentTarget as HTMLInputElement);
    function over(event: DragEvent) {
      if (!event.dataTransfer?.types.includes('Files')) return;
      event.preventDefault();
      const blocked = fields.inputs.disabled;
      event.dataTransfer.dropEffect = blocked ? 'none' : 'copy';
      if (!blocked) fields.zone.dataset.drag = '';
    }
    function leave(event: DragEvent) {
      if (event.relatedTarget instanceof Node && fields.zone.contains(event.relatedTarget)) return;
      delete fields.zone.dataset.drag;
    }
    function drop(event: DragEvent) {
      event.preventDefault();
      delete fields.zone.dataset.drag;
      if (event.dataTransfer) queue.drop(event.dataTransfer.files);
    }
    async function submit(event: SubmitEvent) {
      event.preventDefault();
      if (!form.reportValidity()) return;
      fields.list.querySelectorAll('video').forEach(video => video.pause());
      write();
      const button = event.submitter;
      const only = button instanceof HTMLButtonElement && button.name === 'retry' ? Number(button.value) : undefined;
      const target = await queue.submit({ title: fields.title.value.trim(), number: fields.number?.value.trim() || '' }, only);
      if (target) location.replace(target);
      else if (queue.snapshot().error) feedback.current?.focus();
    }
    // Never replace inputs: a student may already have taken a photo or typed
    // a story by the time this module arrives over the classroom network.
    write();
    fields.pickers.forEach(input => {
      if (input.files?.length) read(input);
      input.addEventListener('change', pick);
    });
    fields.zone.addEventListener('dragover', over);
    fields.zone.addEventListener('dragleave', leave);
    fields.zone.addEventListener('drop', drop);
    // Native maxlength counts UTF-16 units. The enhanced form and Go count characters.
    fields.article.removeAttribute('maxlength');
    fields.article.addEventListener('input', write);
    form.addEventListener('submit', submit);
    form.dataset.enhanced = '';
    return () => {
      fields.pickers.forEach(input => input.removeEventListener('change', pick));
      fields.zone.removeEventListener('dragover', over);
      fields.zone.removeEventListener('dragleave', leave);
      fields.zone.removeEventListener('drop', drop);
      fields.article.removeEventListener('input', write);
      fields.article.maxLength = Number(form.dataset.maxChars);
      form.removeEventListener('submit', submit);
      delete form.dataset.enhanced;
    };
  }, [form, fields, queue]);
  useEffect(() => {
    if (!remaining) return;
    function protect(event: BeforeUnloadEvent) {
      if (queue.snapshot().complete) return;
      event.preventDefault();
      event.returnValue = true;
    }
    window.addEventListener('beforeunload', protect);
    return () => window.removeEventListener('beforeunload', protect);
  }, [remaining, queue]);

  const saving = progress?.percent === 100 && progress.detail.includes('正在保存');
  const message = progress ? `${saving ? '正在保存' : '正在交'}第 ${progress.index} 件，共 ${progress.total} 件`
    : complete ? '老师已收到，正在打开作品…' : status || (error ? '还不能交' : '');
  const failure = failed && files.find(file => file.state === 'failed');
  const detail = progress ? `${progress.label}：${progress.detail}`
    : error || (failure ? `${failure.file.name}：${failure.error}` : article?.error);
  return <>
    {fields.pickers.map(input => createPortal(<SelectionSummary files={files} source={input.id as Selection['source']} />,
      input.closest('.file-drop')!.querySelector<HTMLElement>('[role=status]')!, input.id))}
    {createPortal(<Selections files={files} queue={queue} busy={busy} waiting={waiting} multiple={remaining > 1} />, fields.list)}
    {createPortal(article && <>
      {article.state === 'saved' ? '老师已收到文章' : `已写 ${article.length} 字`}
      {article.state === 'failed' && <span className="danger"> {article.error}</span>}
      {article.state === 'failed' && remaining > 1 && <button type="submit" className="button button-soft"
        disabled={waiting || busy} name="retry" value={article.key}>重传文章</button>}
    </>, fields.count)}
    <div id="upload-feedback" ref={feedback} tabIndex={-1} hidden={!message}
      data-state={saving ? 'saving' : progress ? 'uploading' : error || failed ? 'error' : 'done'}>
      <div role="status" id="upload-status" aria-atomic="true">{message}</div>
      {progress && <div className="personal-progress">
        <progress id="upload-progress" max={100} value={progress.percent ?? undefined} aria-label={progress.label} />
        <span id="upload-percent">{progress.percent !== null && `${progress.percent}%`}</span>
      </div>}
      <p id="upload-details">{detail}</p>
      {!!saved && !!remaining && !busy && <p>老师已收到的作品不用再传。改名只会影响还没交的作品。</p>}
    </div>
    {saved && !remaining && !busy ? <a href={form.action} className="button">查看已交作品</a>
      : <button className="button upload-submit" type="submit" disabled={busy || waiting}>
        {busy ? complete ? '老师已收到' : saving ? '正在保存…' : '正在交…' : waiting ? '请稍等再传' : action}
      </button>}
  </>;
}

function EditWork({ title, confirm }: { title: HTMLInputElement; confirm: string }) {
  const [name, setName] = useState(title.value);
  useEffect(() => {
    const read = () => setName(title.value);
    title.addEventListener('input', read);
    return () => title.removeEventListener('input', read);
  }, [title]);
  return <>
    <button className="button" name="action" value="save" disabled={!name.trim()}>保存名称</button>
    {name !== title.defaultValue && <button type="button" className="text-button" onClick={() => {
      title.value = title.defaultValue;
      setName(title.value);
      title.focus();
    }}>恢复原名</button>}
    <button name="action" value="delete" formNoValidate data-confirm={confirm} className="text-button danger">删除作品</button>
  </>;
}

const form = document.querySelector<HTMLFormElement>('#upload-form');
if (form && 'XMLHttpRequest' in window && 'FormData' in window) {
  const data = form.dataset;
  const queue = createSubmission({
    url: form.action, csrf: form.querySelector<HTMLInputElement>('[name=csrf]')!.value,
    requestId: form.querySelector<HTMLInputElement>('[name=request_id]')!.value,
    // The number input disappears as soon as the first work registers it.
    registeredNumber: data.studentNumber,
  }, {
    formats: data.formats!.split(','), maxFiles: Number(data.maxFiles), maxChars: Number(data.maxChars),
    maxUploadMB: Number(data.maxUploadMb), timeoutMs: Number(data.timeoutMs),
  }, transfer);
  createRoot(form.querySelector('#personal-result')!).render(<Submit form={form} queue={queue} />);
}

for (const editor of document.querySelectorAll<HTMLDetailsElement>('.personal-editor')) {
  function open() {
    const controls = editor.querySelector<HTMLElement>('[data-work-actions]')!;
    const title = editor.querySelector<HTMLInputElement>('[name=title]')!;
    const confirm = controls.querySelector<HTMLElement>('[data-confirm]')!.dataset.confirm!;
    createRoot(controls).render(<EditWork title={title} confirm={confirm} />);
  }
  if (editor.open) open();
  else editor.addEventListener('toggle', open, { once: true });
}

const prompts = document.getElementById('personal-prompts');
if (prompts) {
  const root = createRoot(prompts);
  void import('./personal-stories').then(({ Stories }) => root.render(<Stories />), () => {
    root.render(<p role="alert">提示词没能打开。请检查网络，交完作品后再刷新页面。</p>);
  });
}
