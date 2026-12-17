import { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';

type Row = { element: HTMLElement; text: string };

// The rows and their forms stay mounted: clearing a filter must not clear an edit.
function SectionFilter({ rows, label, id }: { rows: Row[]; label: string; id?: string }) {
  const [value, setValue] = useState('');
  const [count, setCount] = useState(rows.length);
  const query = value.trim().toLowerCase();
  useEffect(() => {
    let found = 0;
    for (const row of rows) {
      const hidden = !row.text.includes(query);
      if (!hidden) found++;
      if (row.element.hidden !== hidden) row.element.hidden = hidden;
    }
    setCount(found);
  }, [query, rows]);
  useEffect(() => {
    function followLink() {
      if (rows.some(row => row.element.hidden && row.element.matches(':target'))) setValue('');
    }
    window.addEventListener('hashchange', followLink);
    return () => window.removeEventListener('hashchange', followLink);
  }, [rows]);
  return <>
    <input type="search" id={id} aria-label={label} placeholder={label} autoComplete="off"
      value={value} onChange={event => setValue(event.currentTarget.value)} />
    <span role="status" id={id === 'account-search' ? 'account-empty' : undefined}>
      {query && (count ? `找到 ${count} 项` : '没有匹配项，请换个关键词。')}
    </span>
  </>;
}

export function sectionFilter(slot: HTMLElement, selector: string, label: string, id?: string) {
  const rows = Array.from(slot.parentElement!.querySelectorAll<HTMLElement>(selector), element => ({
    element, text: (element.querySelector('[data-search-text]') ?? element).textContent!.toLowerCase(),
  }));
  if (rows.length > 3 || (rows.length && id)) createRoot(slot).render(<SectionFilter rows={rows} label={label} id={id} />);
}
