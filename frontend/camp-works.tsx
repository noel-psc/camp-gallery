import { useEffect, useLayoutEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { chars } from './camp-upload-queue';

function WorkFilter({ works, published }: { works: HTMLElement[]; published: number }) {
  const [onlyPublished, select] = useState(false);
  useEffect(() => {
    for (const work of works) {
      work.hidden = onlyPublished && !work.hasAttribute('data-published');
      if (work.hidden) work.querySelector('video')?.pause();
    }
  }, [works, onlyPublished]);
  return <label className="camp-check">
    <input type="checkbox" checked={onlyPublished} onChange={event => select(event.target.checked)} />
    只看已入选的作品（{published} 件）
  </label>;
}

function EditWork({ form, limit, confirm }: { form: HTMLFormElement; limit: number; confirm: string }) {
  const [title] = useState(() => form.querySelector<HTMLInputElement>('[name=title]')!);
  const [body] = useState(() => form.querySelector<HTMLTextAreaElement>('[name=body]'));
  const [name, setName] = useState(title.value);
  const [text, setText] = useState(body?.value);
  useLayoutEffect(() => {
    const read = () => { setName(title.value); setText(body?.value); };
    form.addEventListener('input', read);
    return () => form.removeEventListener('input', read);
  }, [form, title, body]);
  const changed = name !== title.defaultValue || text !== body?.defaultValue;
  const length = chars(text || '');
  const error = !name.trim() ? '请写上作品名称。' : body && !length ? '感想不能为空。'
    : length > limit ? `感想最多 ${limit} 字，请删掉 ${length - limit} 字。` : '';
  return <>
    {body && <span className="collaborative-char-count">{length} / {limit} 字</span>}
    {error && <span role="alert">{error}</span>}
    <button type="submit" name="action" value="save" disabled={!!error} className="collaborative-btn collaborative-btn-soft">保存修改</button>
    {changed && <button type="button" className="collaborative-text-btn" onClick={() => {
      form.reset();
      setName(title.value);
      setText(body?.value);
      title.focus();
    }}>放弃修改</button>}
    <button type="submit" name="action" value="delete" formNoValidate data-confirm={confirm}
      className="collaborative-btn collaborative-btn-danger">移除</button>
  </>;
}

export function mountWorks(section: HTMLElement) {
  const works = Array.from(section.querySelectorAll<HTMLElement>('.collaborative-media-item'));
  const published = section.querySelectorAll('[data-published]').length;
  if (published && published < works.length) {
    createRoot(section.querySelector('[data-work-filter]')!).render(<WorkFilter works={works} published={published} />);
  }
  // Keep the native edit form usable immediately. Only mount tools for an open work.
  for (const work of works) {
    const details = work.querySelector('details');
    if (!details) continue;
    function edit() {
      const form = work.querySelector('form')!;
      const confirm = form.querySelector<HTMLButtonElement>('[data-confirm]')!.dataset.confirm!;
      createRoot(form.querySelector('[data-work-actions]')!).render(
        <EditWork form={form} confirm={confirm} limit={Number(section.dataset.maxTextChars)} />,
      );
    }
    if (details.open) edit();
    else details.addEventListener('toggle', edit, { once: true });
  }
}
