import { memo, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { mountImport } from './roster/import';
import { mountIndividual } from './roster/individual';
import { RosterDownloads } from './roster/print';

type Filters = { q: string; class: string; group: string; submission?: string };
type Group = { no: number; name: string; station: string; order: number; submitted?: number; total: number };
type Student = { id: number; name: string; code: string; className: string; group: number; works?: number; href?: string };
type Roster = {
  campaign: number;
  archived: boolean;
  canManage: boolean;
  groupsOnly: boolean;
  classes: string[];
  groups: Group[];
  total: number;
  filters: Filters;
} & (
  | { historical: true; students: Student[] }
  | { historical: false; students: (Student & { href: string })[]; submitted?: number; qrURL?: string; printVersion?: string }
);

const path = '/admin/collaborative/students';
const clear = { q: '', class: '', group: '' };

function query(campaign: number, filters: Filters) {
  const params = new URLSearchParams({ campaign: String(campaign) });
  for (const [key, value] of Object.entries(filters)) if (value) params.set(key, value);
  return params.toString();
}

// A teacher can be reading down the list or editing a name when a submission
// arrives. Counts advance immediately; changing the set/order of rows is explicit.
function useRoster(initial: Roster, entered: string) {
  const [filters, setFilters] = useState(initial.filters);
  const [view, setView] = useState({ data: initial, rows: initial.students });
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [search, setSearch] = useState(entered);
  const key = query(initial.campaign, filters);

  function select(next: Filters) {
    setSearch(next.q);
    const nextKey = query(initial.campaign, next);
    if (nextKey !== key) {
      history.pushState(null, '', `${path}?${nextKey}#roster`);
      setFilters(next);
    } else {
      setRetry(n => n + 1);
    }
  }

  useEffect(() => {
    function restore() {
      const p = new URLSearchParams(location.search);
      const next: Filters = { q: p.get('q') || '', class: p.get('class') || '', group: p.get('group') || '' };
      if (!initial.historical) next.submission = p.get('submission') || '';
      setSearch(next.q);
      setFilters(next);
    }
    window.addEventListener('popstate', restore);
    return () => window.removeEventListener('popstate', restore);
  }, [initial.historical]);

  useEffect(() => {
    const status = document.getElementById('live-status')!;
    const controller = new AbortController();
    let running = false;
    let again = false;
    let apply = true;
    async function refresh() {
      if (running) {
        again = true;
        return;
      }
      running = true;
      if (apply) setPending(true);
      try {
        const response = await fetch(`${path}?${key}&view=roster`, {
          signal: controller.signal, headers: { Accept: 'application/json' },
        });
        if (controller.signal.aborted || !status.isConnected) return;
        if (response.redirected || [401, 403, 404].includes(response.status)) {
          location.replace(`${path}?${key}`);
          return;
        }
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const data: Roster = await response.json();
        if (controller.signal.aborted || !status.isConnected) return;
        if (data.archived !== initial.archived || data.canManage !== initial.canManage || data.historical !== initial.historical) {
          location.replace(`${path}?${key}`);
          return;
        }
        const replace = apply;
        setView(({ rows }) => {
          const stable = rows.length === data.students.length && rows.every((student, i) => student.id === data.students[i].id);
          return { data, rows: replace || stable ? data.students : rows };
        });
        apply = false;
        setFailed(false);
      } catch {
        if (!controller.signal.aborted) setFailed(true);
      } finally {
        running = false;
        if (!controller.signal.aborted) {
          setPending(false);
          if (again) {
            again = false;
            void refresh();
          }
        }
      }
    }
    status.addEventListener('rosterchange', refresh);
    // The first stream snapshot closes the gap between the HTML and the live subscription.
    if (filters === initial.filters && retry === 0) {
      apply = false;
      if (status.dataset.connected) void refresh();
    } else {
      void refresh();
    }
    return () => {
      controller.abort();
      status.removeEventListener('rosterchange', refresh);
    };
  }, [initial, filters, key, retry]);

  return { ...view, filters, key, search, setSearch, select, pending, failed, retryLoad: () => setRetry(n => n + 1),
    accept: () => setView(current => ({ data: current.data, rows: current.data.students })) };
}

type RowProps = { student: Student; data: Roster; csrf: string; stale: boolean };

function StudentEdit({ student, data, csrf, stale }: RowProps) {
  const [saved, setSaved] = useState(student);
  const [name, setName] = useState(saved.name);
  const [group, setGroup] = useState(saved.group);
  const changed = saved.name !== student.name || saved.group !== student.group || saved.href !== student.href ||
    saved.code !== student.code || saved.className !== student.className;
  const dirty = name !== saved.name || group !== saved.group;
  return <form method="post" action={`${path}?campaign=${data.campaign}`} onSubmit={event => {
    if (stale || changed) event.preventDefault();
  }}>
    <input type="hidden" name="csrf" value={csrf} />
    <input type="hidden" name="student_id" value={student.id} />
    <input type="hidden" name="original_name" value={saved.name} />
    <input type="hidden" name="original_group_no" value={saved.group} />
    <label>姓名<input name="name" value={name} onChange={e => setName(e.target.value)} maxLength={80} required /></label>
    <label>小组<select name="group_no" value={group} onChange={e => setGroup(Number(e.target.value))}>
      {data.groups.map(g => <option key={g.no} value={g.no}>{g.name}{!data.groupsOnly && ` · ${g.station}`}</option>)}
    </select></label>
    {stale ? <p className="roster-error" role="alert">请先更新名单，再核对这名学生的姓名和小组。</p> :
      changed ? <p className="roster-error" role="alert">这名学生的信息已变。请核对新信息再修改。</p> :
      !data.historical && group !== saved.group && <p role="status">个人作品会转入新组，已发布的成果和二维码不变。</p>}
    <div className="row-buttons">
      <button className="roster-primary" name="action" value="update_student" disabled={stale || changed}>保存</button>
      {!stale && (changed || dirty ? <button type="button" onClick={() => {
        setSaved(student);
        setName(student.name);
        setGroup(student.group);
      }}>{changed ? '载入新信息' : '撤销修改'}</button> :
        !data.historical && <button className="roster-error" name="action" value="reset_token" formNoValidate
          data-confirm={`重置${student.className}的${student.name}（${student.code}）的访问码？原二维码立即失效，作品保留。请重新下载并发送新二维码。`}>重置访问码</button>)}
    </div>
  </form>;
}

const StudentRow = memo(function StudentRow({ student, data, csrf, stale, actions }: RowProps & { actions: boolean }) {
  const [editing, setEditing] = useState(false);
  const group = data.groups[student.group - 1];
  const id = !data.historical && `campaign=${data.campaign}&student=${student.id}`;
  return <tr>
    <td className="pupil">
      {data.historical ? <strong>{student.name}</strong> :
        <a href={student.href} target="_blank" rel="noopener" aria-label={`查看${student.name}的个人空间`}><strong>{student.name}</strong></a>}
      <small>{student.code}</small>
    </td>
    <td className="grade">{student.className}</td>
    <td className="assignment">{group.name}{!data.groupsOnly && ` · 第${group.order}站 ${group.station}`}</td>
    {!data.historical && <td className={student.works ? 'received' : 'outstanding'}>{student.works ? `已交 ${student.works} 件` : '未交'}</td>}
    {actions && <td className="student-actions">
      {id && <a href={`/admin/collaborative/upload?${id}#teacher-student`}>{data.archived ? '补录' : '代传'}</a>}
      {data.canManage && <details onToggle={event => setEditing(event.currentTarget.open)}>
        {data.historical ? <summary aria-label={`编辑${student.name}的姓名和小组`}>编辑</summary> :
          <summary aria-label={`${student.name}的更多操作`}>更多</summary>}
        {editing && <div className="student-edit">
          {!data.historical && data.qrURL && <a href={`${data.qrURL}?${id}`}>下载二维码</a>}
          {!data.archived && <StudentEdit student={student} data={data} csrf={csrf} stale={stale} />}
        </div>}
      </details>}
    </td>}
  </tr>;
});

function Classroom({ initial, entered, csrf }: { initial: Roster; entered: string; csrf: string }) {
  const { data, rows, filters, key, select, pending, failed, retryLoad, accept, search, setSearch } = useRoster(initial, entered);
  const changed = rows !== data.students;
  const actions = !data.historical || (data.canManage && !data.archived);
  const busy = pending || data.filters.q !== filters.q || data.filters.class !== filters.class ||
    data.filters.group !== filters.group || (data.filters.submission ?? '') !== (filters.submission ?? '');
  const dirty = search !== filters.q;
  const unavailable = busy || failed || changed || dirty || !rows.length;
  const states = data.historical ? null : [
    ['', '全部', data.total], ['missing', '未交', data.total - (data.submitted ?? 0)], ['submitted', '已交', data.submitted ?? 0],
  ] as const;
  const filtered = Object.values(filters).some(Boolean) || dirty;
  function change(values: Partial<Filters>) {
    select({ ...filters, q: search.trim(), ...values });
  }
  return <>
    {(filtered || data.classes.length > 0 || rows.length > 0) && <form className="classroom-filters" method="get" action={path} onSubmit={event => {
      if ((event.nativeEvent as SubmitEvent).submitter?.hasAttribute('data-download')) return;
      event.preventDefault();
      change({});
    }}>
      <input type="hidden" name="campaign" value={data.campaign} />
      {!data.historical && <input type="hidden" name="submission" value={filters.submission ?? ''} />}
      <div className="lookup">
        <div className="search-box">
          <input type="search" name="q" aria-label="姓名、编号或班级" placeholder="姓名、编号或班级" maxLength={80} value={search} onChange={e => setSearch(e.target.value)} />
          <button type="submit">搜索</button>
        </div>
        <select name="class" aria-label="班级" value={filters.class} onChange={e => change({ class: e.target.value })}>
          <option value="">全部班级</option>
          {filters.class && !data.classes.includes(filters.class) && <option value={filters.class}>{filters.class}</option>}
          {data.classes.map(cls => <option key={cls} value={cls}>{cls}</option>)}
        </select>
        <select name="group" aria-label="按小组筛选" title={data.historical ? undefined : '已交人数 / 全组人数'} value={filters.group} onChange={e => change({ group: e.target.value })}>
          <option value="">全部小组</option>
          {data.groups.map(g => <option key={g.no} value={g.no}>{g.name}{data.historical ? ` · ${g.station}（${g.total} 人）` :
            ` 已交 ${g.submitted ?? 0}/${g.total}${data.groupsOnly ? '' : ` · ${g.station}`}`}</option>)}
        </select>
        {filtered && <button className="clear" type="button" onClick={() => select(clear)}>清除筛选</button>}
      </div>
      <div className="roster-tools">
        {states ? <div className="state-tabs" role="group" aria-label="提交状态">
          {states.map(([value, text, count]) => <button type="button" key={value} aria-pressed={(filters.submission ?? '') === value} onClick={() => change({ submission: value })}>
            {text} <b>{busy ? '…' : count}</b>
          </button>)}
        </div> : <strong>共 {busy ? '…' : rows.length} 人</strong>}
        {data.historical ? data.canManage && <button data-download name="format" value="csv" disabled={unavailable}>导出名单 CSV</button> :
          data.qrURL && <RosterDownloads disabled={unavailable} rows={data.students} count={rows.length} qrURL={data.qrURL}
            version={data.printVersion ?? ''} checkURL={`${path}?${key}&view=roster`} />}
      </div>
    </form>}
    <div role="status" className="roster-message">
      {pending ? '正在查找…' : failed ? <>名单未能更新。<button onClick={retryLoad}>重试</button></> :
        changed ? <>{data.historical ? '小组成员' : '学生信息或提交情况'}有变，以下是更新前的名单。<button onClick={accept}>更新名单</button></> :
        dirty ? '按回车或点「搜索」查看结果。' : null}
    </div>
    {!busy && (rows.length ? <table className="students-table" aria-label={data.historical ? '小组成员' : '学生名单'}>
      <thead><tr>
        <th>{data.historical ? '姓名' : '学生'} / 编号</th><th>班级</th><th>{data.groupsOnly ? '小组' : '小组与站点'}</th>
        {!data.historical && <th>提交情况</th>}{actions && <th>操作</th>}
      </tr></thead>
      <tbody>{rows.map(student => <StudentRow key={student.id} student={student} data={data} csrf={csrf} stale={changed || failed} actions={actions} />)}</tbody>
    </table> : <p className="empty-roster">{data.historical ? (filtered ? '没有符合条件的成员。' : '本期还没有小组成员。') :
      filters.submission === 'missing' && data.total ? '这些学生都交齐了。' : filtered ? '没有符合条件的学生。' : data.canManage ? '本期还没有学生。' : '本期还没有学生，请联系负责人导入名单。'}</p>)}
  </>;
}

mountIndividual();
const root = document.getElementById('classroom-list');
if (root) {
  const initial: Roster = JSON.parse(document.getElementById('roster-data')!.textContent!);
  if (initial.canManage && !initial.archived) {
    mountImport(initial.groups.map(group => initial.groupsOnly ? group.name : `${group.name} · ${group.station}`));
  }
  const entered = root.querySelector<HTMLInputElement>('[name=q]')?.value ?? initial.filters.q;
  createRoot(root).render(<Classroom initial={initial} csrf={root.dataset.csrf!} entered={entered} />);
} else {
  mountImport();
}
