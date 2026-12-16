import { memo, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';

type Filters = { q: string; class: string; group: string; submission: string };
type Group = { no: number; name: string; station: string; order: number };
type Student = { id: number; name: string; code: string; className: string; group: number; works: number; href: string };
type Roster = {
  campaign: number;
  archived: boolean;
  canManage: boolean;
  groupsOnly: boolean;
  classes: string[];
  groups: Group[];
  students: Student[];
  total: number;
  submitted: number;
  filters: Filters;
  qrURL: string;
};

const path = '/admin/collaborative/students';
const root = document.getElementById('classroom-list')!;
const initial: Roster = JSON.parse(document.getElementById('roster-data')!.textContent!);
const clear = { q: '', class: '', group: '', submission: '' };
const campaign = String(initial.campaign);

function query(filters: Filters) {
  const params = new URLSearchParams({ campaign });
  for (const [key, value] of Object.entries(filters)) if (value) params.set(key, value);
  return params.toString();
}

// A teacher can be reading down the list or editing a name when a submission
// arrives. Counts advance immediately; changing the set/order of rows is explicit.
function useRoster() {
  const [filters, setFilters] = useState(initial.filters);
  const [view, setView] = useState({ data: initial, rows: initial.students });
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [search, setSearch] = useState(filters.q);
  const key = query(filters);

  function select(next: Filters) {
    setSearch(next.q);
    if (query(next) !== key) {
      history.pushState(null, '', `${path}?${query(next)}#roster`);
      setFilters(next);
    } else {
      setRetry(n => n + 1);
    }
  }

  useEffect(() => {
    function restore() {
      const p = new URLSearchParams(location.search);
      const next = { q: p.get('q') || '', class: p.get('class') || '', group: p.get('group') || '', submission: p.get('submission') || '' };
      setSearch(next.q);
      setFilters(next);
    }
    window.addEventListener('popstate', restore);
    return () => window.removeEventListener('popstate', restore);
  }, []);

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
        if (response.redirected || [401, 403, 404].includes(response.status)) {
          location.reload();
          return;
        }
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const data: Roster = await response.json();
        if (controller.signal.aborted) return;
        if (data.archived !== initial.archived || data.canManage !== initial.canManage) {
          location.reload();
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
  }, [filters, retry]);

  return { ...view, filters, search, setSearch, select, pending, failed, retryLoad: () => setRetry(n => n + 1),
    accept: () => setView(current => ({ data: current.data, rows: current.data.students })) };
}

const StudentRow = memo(function StudentRow({ student, data }: { student: Student; data: Roster }) {
  const [editing, setEditing] = useState(false);
  const group = data.groups[student.group - 1];
  const id = `campaign=${campaign}&student=${student.id}`;
  return <tr>
    <td className="pupil"><strong>{student.name}</strong><small>{student.code}</small></td>
    <td className="grade">{student.className}</td>
    <td className="assignment">{group.name}{!data.groupsOnly && ` · 第${group.order}站 ${group.station}`}</td>
    <td className={student.works ? 'received' : 'outstanding'}>{student.works ? `已交 ${student.works} 件` : '未交'}</td>
    <td className="student-actions">
      <a href={student.href} target="_blank" rel="noopener">查看</a>
      <a href={`/admin/collaborative/upload?${id}#teacher-student`}>{data.archived ? '补录' : '代传'}</a>
      {data.canManage && <details onToggle={event => setEditing(event.currentTarget.open)}>
        <summary aria-label={`${student.name}的更多操作`}>更多</summary>
        {editing && <div className="student-edit">
          <a href={`${data.qrURL}?${id}`}>下载二维码</a>
          {!data.archived && <form method="post" action={`${path}?campaign=${campaign}`}>
            <input type="hidden" name="csrf" value={root.dataset.csrf} />
            <input type="hidden" name="student_id" value={student.id} />
            <label>姓名<input name="name" defaultValue={student.name} maxLength={80} required /></label>
            <label>小组<select name="group_no" defaultValue={student.group}>
              {data.groups.map(g => <option key={g.no} value={g.no}>{g.name}</option>)}
            </select></label>
            <div className="row-buttons">
              <button className="roster-primary" name="action" value="update_student">保存</button>
              <button className="roster-error" name="action" value="reset_token" data-confirm="重置后原二维码立即失效，原作品保留，需重新下载并发送新二维码。确定重置吗？">重置访问码</button>
            </div>
          </form>}
        </div>}
      </details>}
    </td>
  </tr>;
});

function Classroom() {
  const { data, rows, filters, select, pending, failed, retryLoad, accept, search, setSearch } = useRoster();
  const changed = rows !== data.students;
  const busy = pending || data.filters.q !== filters.q || data.filters.class !== filters.class ||
    data.filters.group !== filters.group || data.filters.submission !== filters.submission;
  const dirty = search !== filters.q;
  const unavailable = busy || failed || changed || dirty || !rows.length;
  const states = [['', '全部', data.total], ['missing', '未交', data.total - data.submitted], ['submitted', '已交', data.submitted]] as const;
  const filtered = Object.values(filters).some(Boolean) || dirty;
  function change(values: Partial<Filters>) {
    select({ ...filters, q: search.trim(), ...values });
  }
  return <>
    <form className="classroom-filters" method="get" action={path} onSubmit={event => {
      if ((event.nativeEvent as SubmitEvent).submitter?.hasAttribute('data-download')) return;
      event.preventDefault();
      change({});
    }}>
      <input type="hidden" name="campaign" value={campaign} />
      <input type="hidden" name="submission" value={filters.submission} />
      <div className="lookup">
        <div className="search-box">
          <input type="search" name="q" aria-label="姓名、编号或班级" placeholder="姓名、编号或班级" maxLength={80} value={search} onChange={e => setSearch(e.target.value)} />
          <button type="submit">搜索</button>
        </div>
        <select name="class" aria-label="班级" value={filters.class} onChange={e => change({ class: e.target.value })}>
          <option value="">全部班级</option>
          {data.classes.map(cls => <option key={cls}>{cls}</option>)}
        </select>
        <select name="group" aria-label="按小组筛选" value={filters.group} onChange={e => change({ group: e.target.value })}>
          <option value="">全部小组</option>
          {data.groups.map(g => <option key={g.no} value={g.no}>{g.name}{!data.groupsOnly && ` · ${g.station}`}</option>)}
        </select>
        {filtered && <button className="clear" type="button" onClick={() => select(clear)}>清除筛选</button>}
      </div>
      <div className="roster-tools">
        <div className="state-tabs" role="group" aria-label="提交状态">
          {states.map(([value, text, count]) => <button type="button" key={value} aria-pressed={filters.submission === value} onClick={() => change({ submission: value })}>
            {text} <b>{busy ? '…' : count}</b>
          </button>)}
        </div>
        {data.qrURL && <div className="downloads">
          <button data-download formAction={data.qrURL} disabled={unavailable}>下载学生二维码 ZIP</button>
          <button data-download className="roster-primary" name="format" value="csv" disabled={unavailable}>导出名单{!unavailable && `（${rows.length} 人）`}</button>
        </div>}
      </div>
    </form>
    <div role="status" className="roster-message">
      {pending ? '正在查找…' : failed ? <>名单未能更新。<button onClick={retryLoad}>重试</button></> :
        changed ? <>提交情况有变化，以下是更新前的名单。<button onClick={accept}>更新名单</button></> :
        dirty ? '按回车或点「搜索」查看结果。' : null}
    </div>
    {!busy && (rows.length ? <table className="students-table" aria-label="学生名单">
      <thead><tr><th>学生 / 编号</th><th>班级</th><th>{data.groupsOnly ? '小组' : '小组与站点'}</th><th>提交情况</th><th>操作</th></tr></thead>
      <tbody>{rows.map(student => <StudentRow key={student.id} student={student} data={data} />)}</tbody>
    </table> : <p className="empty-roster">{filters.submission === 'missing' && data.total ? '这些学生都交齐了。' : filtered ? '没有符合条件的学生。' : data.canManage ? '本期还没有学生。' : '本期还没有学生，请联系负责人导入名单。'}</p>)}
  </>;
}

createRoot(root).render(<Classroom />);
