import { useEffect, useRef, useState } from 'react';

// Filtering the current page leaves the server's pagination and retry forms intact.
export function listFilter() {
  const rows = Array.from(document.querySelectorAll<HTMLElement>('.ops li'), row => ({
    row, scope: row.dataset.scope, text: row.textContent!.toLowerCase(),
  }));
  const scopes = [['individual', '个人创作'], ['collaborative', '小组研学'], ['project', '项目'], ['team', '教师账号']];
  return <ListFilter rows={rows} options={scopes.filter(([value]) => rows.some(row => row.scope === value))} />;
}

type Row = { row: HTMLElement; text: string; scope?: string };
function ListFilter({ rows, options }: { rows: Row[]; options: string[][] }) {
  const label = '在本页查找操作人、任务或编号';
  const search = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState('');
  const [scope, setScope] = useState('');
  const [count, setCount] = useState(rows.length);
  useEffect(() => {
    const words = query.trim().toLowerCase().split(/\s+/);
    let matches = 0;
    for (const item of rows) {
      const show = (!scope || item.scope === scope) && words.every(word => item.text.includes(word));
      if (item.row.hidden === show) item.row.hidden = !show;
      if (show) matches++;
    }
    setCount(matches);
  }, [query, scope, rows]);
  return <div className="wb-lookup" role="search" aria-label={label}>
    <input ref={search} type="search" aria-label={label} placeholder={label} value={query} onChange={event => setQuery(event.target.value)} />
    {options.length > 1 && <select aria-label="按类型筛选" value={scope} onChange={event => setScope(event.target.value)}>
      <option value="">全部类型</option>
      {options.map(([value, text]) => <option key={value} value={value}>{text}</option>)}
    </select>}
    {(scope || query) && <span role="status">{count ? `共 ${count} 条` : '没有符合条件的记录'}</span>}
    {(scope || query) && <button type="button" className="text-button" onClick={() => {
      search.current?.focus();
      setQuery('');
      setScope('');
    }}>清除筛选</button>}
  </div>;
}
