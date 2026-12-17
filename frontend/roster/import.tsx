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

// A source draft is plain TSV. Only replace its fourth column, leaving the
// original textarea as the single form field used by preview, edit and commit.
function GroupColumn({ value, groups, update }: { value: string; groups: string[]; update: (next: string) => void }) {
  const [problem, setProblem] = useState('');
  useEffect(() => setProblem(''), [value]);
  const lines = value.split('\n');
  if (lines.length > 300) return null;
  const rows = lines.map(line => line.split('\t'));
  if (rows.some(row => row.length !== 4) || (rows[0][0] === '班级' && rows[0][2] === '姓名')) return null;

  function destination(group: string) {
    const number = group.trim().replace(/^第|组$/g, '').trim();
    return /^\+?\d+$/.test(number) ? groups[Number(number) - 1] : undefined;
  }
  function fill(index: number, raw: string) {
    if (/[\r\n\t]/.test(raw)) {
      const numbers = raw.replace(/\r\n?/g, '\n').replace(/\n$/, '').split('\n');
      if (index !== 0 || numbers.length !== rows.length || raw.includes('\t')) {
        setProblem(`未改动组号。请按名单顺序复制 ${rows.length} 行、仅一列组号，粘贴到第一行。`);
        return;
      }
      const invalid = numbers.findIndex(n => n.trim() && !destination(n));
      if (invalid >= 0) {
        setProblem(`未改动组号。第 ${invalid + 1} 行请填 1–${groups.length} 的组号，尚未分组可留空。`);
        return;
      }
      numbers.forEach((number, i) => { rows[i][3] = number.trim(); });
    } else {
      rows[index][3] = raw;
    }
    setProblem('');
    update(rows.map(row => row.join('\t')).join('\n'));
  }
  const missing = rows.reduce((count, row) => count + Number(!destination(row[3])), 0);
  return <section id="roster-groups" aria-labelledby="group-column-title">
    <div className="group-column-head">
      <strong id="group-column-title">分配小组</strong>
      <span role="status">共 {rows.length} 人，{missing ? `还有 ${missing} 人待分组` : '组号已填齐，请预览核对'}</span>
    </div>
    <p>逐人填写组号（1–{groups.length}），按回车换行。也可按下方顺序从表格复制一列组号，粘贴到第一行替换整列。未分组的学生保留空行。</p>
    {problem && <p className="roster-error" role="alert">{problem}</p>}
    <div className="group-column-list">
      {rows.map(([cls, code, name, group], i) => <label key={i}>
        <small>{i + 1}</small>
        <span>{name} <small>{cls} · {code || '编号待补'}</small></span>
        <input type="text" inputMode="numeric" autoComplete="off" enterKeyHint={i + 1 === rows.length ? 'done' : 'next'}
          aria-label={`第${i + 1}行 ${cls} ${code} ${name}的组号`} placeholder="组号" value={group}
          onKeyDown={event => {
            if (event.key !== 'Enter' || event.nativeEvent.isComposing) return;
            event.preventDefault();
            const next = event.currentTarget.closest('label')!.nextElementSibling?.querySelector('input');
            (next ?? event.currentTarget.form!.querySelector<HTMLButtonElement>('[value=preview]'))?.focus();
          }} onChange={event => fill(i, event.target.value)} onPaste={event => {
            const column = event.clipboardData.getData('text/plain');
            if (!/[\r\n\t]/.test(column)) return;
            event.preventDefault();
            fill(i, column);
          }} />
        {group && <small className="group-destination">{destination(group) || '请核对组号'}</small>}
      </label>)}
    </div>
  </section>;
}

function Draft({ form, template, groups }: { form: HTMLFormElement; template?: string; groups?: string[] }) {
  const text = form.querySelector('textarea')!;
  const file = form.querySelector<HTMLInputElement>('[name=roster_file]');
  const [selected, setSelected] = useState(file?.files?.[0]);
  const [value, setValue] = useState(text.value);
  const hasText = Boolean(value);
  const action = useSubmission(form);
  const overLimit = selected && selected.size > 1024 * 1024;
  useEffect(() => {
    function sync() {
      setValue(text.value);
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
    {groups && !selected && value.includes('\t') && <GroupColumn groups={groups} value={value} update={next => {
      text.value = next;
      setValue(next);
    }} />}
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

function ConfirmImport({ form, errors, confirmation }: { form: HTMLFormElement; errors: number; confirmation?: string }) {
  const [confirmed, setConfirmed] = useState(false);
  const action = useSubmission(form);
  return <>
    {confirmation && <label className="roster-check">
      <input type="checkbox" name="apply_conflicts" value="1" required checked={confirmed} onChange={e => setConfirmed(e.target.checked)} />
      {confirmation}
    </label>}
    <div className="roster-row">
      {!errors && <button className="roster-primary" type="submit" name="action" value="commit" disabled={Boolean(confirmation) && !confirmed} aria-disabled={Boolean(action)}>
        {action === 'commit' ? '正在导入…' : '确认导入名单'}
      </button>}
      <button className={errors ? 'roster-primary' : ''} type="submit" name="action" value="edit" formNoValidate aria-disabled={Boolean(action)}>
        {action === 'edit' ? '正在返回…' : '返回修改'}
      </button>
      <a href={form.getAttribute('action')!}>放弃草稿</a>
    </div>
  </>;
}

export function mountImport(groups?: string[]) {
  const draft = document.querySelector<HTMLFormElement>('#roster-draft');
  if (draft) {
    const template = draft.querySelector<HTMLAnchorElement>('[data-template]')?.href;
    createRoot(draft.querySelector('[data-draft-actions]')!).render(<Draft form={draft} template={template} groups={groups} />);
  }
  const review = document.getElementById('roster-review');
  if (!review) return;
  const errors = Number(review.dataset.errors);
  const conflicts = Number(review.dataset.conflicts ?? 0);
  if (errors || conflicts) createRoot(review).render(<ReviewFilter errors={errors} conflicts={conflicts} />);
  const form = document.querySelector<HTMLFormElement>('#roster-confirm');
  if (form) {
    const confirmation = form.querySelector('.roster-check')?.textContent?.trim();
    createRoot(form.querySelector('[data-review-actions]')!).render(<ConfirmImport form={form} errors={errors} confirmation={confirmation} />);
  }
}
