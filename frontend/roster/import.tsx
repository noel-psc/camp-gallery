import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';

// Let the browser post the original text/file and follow the server's redirect.
// Never disable a named submitter mid-submit: older individual forms without an
// action are interpreted as a commit, not a preview.
function useSubmission(form: HTMLFormElement) {
  const [action, setAction] = useState('');
  useEffect(() => {
    let pending = false;
    function submit(event: SubmitEvent) {
      if (event.defaultPrevented) return;
      if (pending) {
        event.preventDefault();
        return;
      }
      pending = true;
      setAction(event.submitter?.getAttribute('value') ?? 'preview');
    }
    function restore() {
      pending = false;
      setAction('');
    }
    form.addEventListener('submit', submit);
    window.addEventListener('pageshow', restore);
    return () => {
      form.removeEventListener('submit', submit);
      window.removeEventListener('pageshow', restore);
    };
  }, [form]);
  return action;
}

function Draft({ form, template }: { form: HTMLFormElement; template?: string }) {
  const text = form.querySelector('textarea')!;
  const file = form.querySelector<HTMLInputElement>('[name=roster_file]');
  const [selected, setSelected] = useState(file?.files?.[0]);
  const [hasText, setHasText] = useState(Boolean(text.value));
  const action = useSubmission(form);
  const overLimit = selected && selected.size > 1024 * 1024;
  useEffect(() => {
    function sync() {
      setHasText(Boolean(text.value));
      setSelected(file?.files?.[0]);
    }
    text.addEventListener('input', sync);
    file?.addEventListener('change', sync);
    window.addEventListener('pageshow', sync);
    return () => {
      text.removeEventListener('input', sync);
      file?.removeEventListener('change', sync);
      window.removeEventListener('pageshow', sync);
    };
  }, [file, text]);
  useEffect(() => {
    const source = document.querySelector<HTMLButtonElement>('#roster-source [value=prefill]');
    if (!source) return;
    if (selected || hasText) source.dataset.confirm = '带入名单会替换当前草稿，确定继续吗？';
    else delete source.dataset.confirm;
  }, [selected, hasText]);
  useEffect(() => {
    text.required = !selected;
    text.readOnly = Boolean(selected);
    file?.setCustomValidity(overLimit ? '请选择不超过 1 MB 的文件。' : '');
  }, [file, text, selected, overLimit]);
  return <>
    {selected && file && <div className="roster-row" role="status">
      {overLimit ? <strong className="roster-error">文件超过 1 MB，请分成几份再导入。</strong> :
        <span>{hasText ? '只预览文件，不导入上方文字。' : '将按所选文件核对名单。'}</span>}
      <button type="button" onClick={() => {
        file.value = '';
        setSelected(undefined);
        text.focus();
      }}>取消选用文件</button>
    </div>}
    <div className="roster-row">
      <button className="roster-primary" type="submit" name="action" value="preview" aria-disabled={Boolean(action)}>
        {action ? '正在核对…' : '预览名单'}
      </button>
      {template && <a href={template}>下载 CSV 模板</a>}
      {(hasText || selected) && <a href={form.getAttribute('action')!}>放弃草稿</a>}
    </div>
  </>;
}

type Review = { errors: number; conflicts: number };

function ReviewFilter({ errors, conflicts }: Review) {
  const [filter, setFilter] = useState('');
  useEffect(() => {
    for (const row of document.querySelectorAll<HTMLTableRowElement>('.roster-preview [data-result]')) {
      row.hidden = Boolean(filter) && row.dataset.result !== filter;
    }
  }, [filter]);
  return <div role="group" aria-label="核对结果筛选" className="roster-review-filter">
    <button type="button" aria-pressed={!filter} onClick={() => setFilter('')}>全部</button>
    {errors > 0 && <button type="button" value="error" aria-pressed={filter === 'error'} onClick={() => setFilter('error')}>有误（{errors}）</button>}
    {conflicts > 0 && <button type="button" value="update_conflict" aria-pressed={filter === 'update_conflict'} onClick={() => setFilter('update_conflict')}>同号变更（{conflicts}）</button>}
    {!errors && filter && <span>筛选只影响查看，确认时按整份名单导入。</span>}
  </div>;
}

function ConfirmImport({ form, errors, conflicts }: Review & { form: HTMLFormElement }) {
  const [confirmed, setConfirmed] = useState(false);
  const action = useSubmission(form);
  const mustConfirm = conflicts > 0 && !errors;
  return <>
    {mustConfirm && <label className="roster-check">
      <input type="checkbox" name="apply_conflicts" value="1" required checked={confirmed} onChange={e => setConfirmed(e.target.checked)} />
      我已核对这 {conflicts} 人的姓名和小组，确认更新，保留原二维码和作品
    </label>}
    <div className="roster-row">
      {!errors && <button className="roster-primary" type="submit" name="action" value="commit" disabled={mustConfirm && !confirmed} aria-disabled={Boolean(action)}>
        {action === 'commit' ? '正在导入…' : '确认导入名单'}
      </button>}
      <button className={errors ? 'roster-primary' : ''} type="submit" name="action" value="edit" formNoValidate aria-disabled={Boolean(action)}>
        {action === 'edit' ? '正在返回…' : '返回修改'}
      </button>
      <a href={form.getAttribute('action')!}>放弃草稿</a>
    </div>
  </>;
}

export function mountImport() {
  const draft = document.querySelector<HTMLFormElement>('#roster-draft');
  if (draft) {
    const template = draft.querySelector<HTMLAnchorElement>('[data-template]')?.href;
    createRoot(draft.querySelector('[data-draft-actions]')!).render(<Draft form={draft} template={template} />);
  }
  const review = document.getElementById('roster-review');
  if (!review) return;
  const errors = Number(review.dataset.errors);
  const conflicts = Number(review.dataset.conflicts ?? 0);
  if (errors || conflicts) createRoot(review).render(<ReviewFilter errors={errors} conflicts={conflicts} />);
  const form = document.querySelector<HTMLFormElement>('#roster-confirm');
  if (form) createRoot(form.querySelector('[data-review-actions]')!).render(<ConfirmImport form={form} errors={errors} conflicts={conflicts} />);
}
