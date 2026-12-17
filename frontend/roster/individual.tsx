import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { RosterDownloads } from './print';

type Filters = { q: string; className: string; submission: string };
type SearchProps = {
  initial: Filters;
  entered: Filters;
  classes: string[];
  activity: string;
  count: number;
  printVersion?: string;
};

function IndividualFilters({ initial, entered, classes, activity, count, printVersion }: SearchProps) {
  const [search, setSearch] = useState(entered.q);
  const [className, setClassName] = useState(entered.className);
  const [state, setState] = useState(entered.submission);
  const dirty = search !== initial.q || className !== initial.className || state !== initial.submission;
  const [stale, setStale] = useState(false);
  useEffect(() => {
    const status = document.getElementById('live-status')!;
    const invalidate = () => setStale(true);
    status.addEventListener('rosterchange', invalidate);
    if (status.dataset.stale) invalidate();
    return () => status.removeEventListener('rosterchange', invalidate);
  }, []);
  const disabled = dirty || stale || !count;
  return <>
    <div className="roster-filters">
      <input id="search" type="search" name="q" value={search} onChange={e => setSearch(e.target.value)} maxLength={80}
        placeholder="姓名、学号或班级" aria-label="搜索姓名、学号或班级" enterKeyHint="search" />
      <select name="class" aria-label="班级" value={className} onChange={e => setClassName(e.target.value)}>
        <option value="">全部班级</option>
        {classes.map(cls => <option key={cls} value={cls}>{cls}</option>)}
      </select>
      <select name="submission" aria-label="提交状态" value={state} onChange={e => setState(e.target.value)}>
        <option value="">全部状态</option>
        <option value="missing">未交</option>
        <option value="submitted">已交</option>
      </select>
      <button type="submit" className="roster-primary">筛选</button>
      {(dirty || search || className || state) && <a href={`/admin?activity=${activity}#students`}>清除筛选</a>}
    </div>
    <div className="roster-row roster-results">
      {(dirty || stale || search || className || state) && <strong role="status">
        {dirty ? '条件已改，请点「筛选」更新名单。' : stale ? '学生信息或提交情况有变，请更新名单。' : `筛选出 ${count} 人`}
      </strong>}
      {printVersion !== undefined && <RosterDownloads disabled={disabled} qrURL="/admin/qr-zip" count={count} version={printVersion}
        checkURL={`/admin?${new URLSearchParams({ activity, q: initial.q, class: initial.className, submission: initial.submission, view: 'roster' })}`} />}
    </div>
  </>;
}

type Identity = { className: string; code: string; name: string; group?: string };
type Group = { value: string; label: string };

// Both forms accept an identifier, never a number: 001 and 1 are distinct.
function StudentFields({ initial, entered, groups, canDelete, submitLabel }: {
  initial: Identity; entered: Identity; groups?: Group[]; canDelete: boolean; submitLabel: string;
}) {
  const [student, setStudent] = useState(entered);
  const dirty = student.className !== initial.className || student.code !== initial.code || student.name !== initial.name || student.group !== initial.group;
  return <>
    <label>班级<input id={groups ? 's-cls' : 'student-class'} name="class_name" required maxLength={80} value={student.className}
      onChange={e => setStudent({ ...student, className: e.target.value })} /></label>
    <label>{groups ? '学号或编号' : '学号'}<input id={groups ? 's-code' : 'student-number'} name={groups ? 'student_code' : 'student_number'}
      required maxLength={32} pattern="[A-Za-z0-9\-]{1,32}" aria-describedby="number-rule" value={student.code}
      onChange={e => setStudent({ ...student, code: e.target.value })} /></label>
    <small id="number-rule">可用英文字母、数字和连字符，保留开头的零。</small>
    <label>姓名<input id={groups ? 's-name' : 'student-name'} name="name" required maxLength={80} value={student.name}
      onChange={e => setStudent({ ...student, name: e.target.value })} /></label>
    {groups && <label>小组<select id="s-grp" name="group_no" required value={student.group} onChange={e => setStudent({ ...student, group: e.target.value })}>
      {groups.map(g => <option key={g.value} value={g.value}>{g.label}</option>)}
    </select></label>}
    <div className="roster-row">
      <button className="roster-primary" type="submit" name="action" value={groups ? 'add_one' : 'save'}>{submitLabel}</button>
      {dirty && <button type="button" onClick={() => setStudent(initial)}>撤销修改</button>}
    </div>
    {canDelete && !dirty && <DeleteStudent student={initial} />}
  </>;
}

function DeleteStudent({ student }: { student: Identity }) {
  const [confirmed, setConfirmed] = useState(false);
  const target = `${student.className}的${student.name}（${student.code || '学号待补充'}）`;
  return <details className="roster-delete" onToggle={e => { if (!e.currentTarget.open) setConfirmed(false); }}>
      <summary>删除学生</summary>
      <p>删除后，原二维码立即失效，全部作品无法恢复。请先导出要保留的作品。</p>
      <label className="roster-check"><input type="checkbox" form="student-delete" name="confirm_delete" value="yes" required
        checked={confirmed} onChange={e => setConfirmed(e.target.checked)} />我确认删除{target}及全部作品</label>
      <button className="roster-error" form="student-delete" type="submit" name="action" value="delete" disabled={!confirmed}
        data-confirm={`确定删除${target}及全部作品？原二维码将失效，此操作无法撤销。`}>删除学生及作品</button>
    </details>;
}

export function mountIndividual() {
  const filters = document.getElementById('individual-filters');
  if (filters) {
    const search = filters.querySelector<HTMLInputElement>('#search')!;
    const classes = filters.querySelector<HTMLSelectElement>('[name=class]')!;
    const status = filters.querySelector<HTMLSelectElement>('[name=submission]')!;
    const initial = {
      q: search.defaultValue,
      className: classes.querySelector<HTMLOptionElement>('option[selected]')?.value ?? '',
      submission: status.querySelector<HTMLOptionElement>('option[selected]')?.value ?? '',
    };
    const entered = { q: search.value, className: classes.value, submission: status.value };
    createRoot(filters).render(<IndividualFilters initial={initial} entered={entered} activity={search.form!.querySelector<HTMLInputElement>('[name=activity]')!.value}
      classes={Array.from(classes.options, o => o.value).filter(Boolean)} count={Number(filters.dataset.count)} printVersion={filters.dataset.printVersion} />);
  }
  const fields = document.getElementById('student-fields');
  if (fields) {
    const groups = fields.querySelector<HTMLSelectElement>('#s-grp');
    const cls = fields.querySelector<HTMLInputElement>('[name=class_name]')!;
    const code = fields.querySelector<HTMLInputElement>('[name=student_code], [name=student_number]')!;
    const name = fields.querySelector<HTMLInputElement>('[name=name]')!;
    const initial = { className: cls.defaultValue, code: code.defaultValue, name: name.defaultValue,
      group: groups?.querySelector<HTMLOptionElement>('option[selected]')?.value ?? groups?.options[0]?.value };
    const entered = { className: cls.value, code: code.value, name: name.value, group: groups?.value };
    const submitLabel = fields.querySelector('button[name=action]')!.textContent!;
    createRoot(fields).render(<StudentFields initial={initial} entered={entered} groups={groups ? Array.from(groups.options, option => ({ value: option.value, label: option.text })) : undefined}
      submitLabel={submitLabel} canDelete={Boolean(document.getElementById('student-delete'))} />);
  }
}
