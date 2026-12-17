import { useLayoutEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import type { Station } from '../workspace/stream';

type Choice = {
  id: string;
  label: string;
  base?: string;
  station?: string;
  group?: string;
  number?: string;
};
type Filter = { name: string; label: string; value: string; options: Choice[] };

function readFilter(select: HTMLSelectElement): Filter {
  return {
    name: select.name,
    label: select.getAttribute('aria-label')!,
    value: select.value,
    options: Array.from(select.options, option => ({
      id: option.value, label: option.text, base: option.dataset.label, station: option.dataset.station,
      group: option.dataset.group, number: option.dataset.number,
    })),
  };
}

function choiceLabel(item: Choice, counts?: Map<string, number>) {
  if (!item.base || !counts) return item.label;
  const assets = counts.get(item.station ?? item.id);
  return assets === undefined ? item.label : `${item.base} · ${assets} 件`;
}

function Scope({ stations, groups, students, counts }: {
  stations: Filter; groups?: Filter; students?: Filter; counts?: Map<string, number>;
}) {
  const [station, setStation] = useState(stations.value);
  const [group, setGroup] = useState(groups?.value || '');
  const [student, setStudent] = useState(students?.value || '');
  const stationNo = stations.options.find(item => item.id === station)?.number;

  // Keep an explicitly requested filter visible, even if a student has since
  // moved. Only clear dependent choices when the teacher changes the scope.
  function select(filter: Filter, selected: string, change: (value: string) => void, matches?: (item: Choice) => boolean) {
    return <select name={filter.name} aria-label={filter.label} value={selected} onChange={event => change(event.target.value)}>
      {filter.options.map(item => !item.id || item.id === selected || !matches || matches(item)
        ? <option key={item.id} value={item.id}>{choiceLabel(item, counts)}</option> : null)}
    </select>;
  }

  return <>
    {select(stations, station, id => {
      setStation(id);
      if (id && group && groups?.options.find(item => item.id === group)?.station !== id) setGroup('');
      const number = stations.options.find(item => item.id === id)?.number;
      if (id && student && students?.options.find(item => item.id === student)?.station !== number) setStudent('');
    })}
    {groups && select(groups, group, id => {
      setGroup(id);
      if (id && student && students?.options.find(item => item.id === student)?.group !== id) setStudent('');
    }, item => !station || item.station === station)}
    {students && select(students, student, setStudent, item => (!group || item.group === group) && (!station || item.station === stationNo))}
  </>;
}

function Selection({ boxes, singles, restoreY }: {
  boxes: HTMLInputElement[]; singles: NodeListOf<HTMLFieldSetElement>; restoreY: number;
}) {
  const total = boxes.length;
  const count = () => boxes.reduce((n, item) => n + Number(item.checked), 0);
  const [selected, setSelected] = useState(count);
  const all = useRef<HTMLInputElement>(null);
  const active = selected > 0;
  const checked = selected === total;
  const [notice, setNotice] = useState(() => {
    const message = document.querySelector<HTMLElement>('.collaborative-flash-success');
    if (message && restoreY > message.offsetTop + message.offsetHeight) return message.textContent;
    return '';
  });

  useLayoutEffect(() => {
    function update() {
      const n = count();
      setSelected(n);
      if (n) setNotice('');
    }
    for (const box of boxes) box.addEventListener('change', update);
    window.addEventListener('pageshow', update);
    return () => {
      for (const box of boxes) box.removeEventListener('change', update);
      window.removeEventListener('pageshow', update);
    };
  }, [boxes]);

  useLayoutEffect(() => {
    all.current!.indeterminate = active && !checked;
    for (const single of singles) single.disabled = active;
  }, [active, checked, singles]);

  function toggle(value: boolean) {
    setNotice('');
    for (const box of boxes) box.checked = value;
    setSelected(value ? total : 0);
  }

  return <>
    <label className="editor-choice"><input type="checkbox" id="collaborative-inbox-all" ref={all} checked={checked}
      onChange={event => toggle(event.target.checked)} /> 全选本页</label>
    <span className="editor-detail" id="collaborative-inbox-count" role="status">{active ? `本页已选 ${selected} 条` : `本页 ${total} 条`}</span>
    {!active && notice && <span role="status">{notice}</span>}
    <button type="submit" className="collaborative-btn" hidden={!active} disabled={!active}>选入各自草稿</button>
    {active && <button type="button" className="collaborative-text-btn" onClick={() => {
      toggle(false);
      all.current!.focus();
    }}>取消选择</button>}
  </>;
}

export function mountInbox(inbox: HTMLElement) {
  const scope = inbox.querySelector<HTMLElement>('#editor-scope')!;
  const group = scope.querySelector<HTMLSelectElement>('select[name=group]');
  const stations = readFilter(scope.querySelector<HTMLSelectElement>('select[name=station]')!);
  const student = scope.querySelector<HTMLSelectElement>('select[name=student]');
  const students = student ? readFilter(student) : undefined;
  const groups = group ? readFilter(group) : undefined;
  const root = createRoot(scope);
  const status = inbox.querySelector<HTMLElement>('#live-status')!;
  const refresh = inbox.querySelector<HTMLAnchorElement>('#editor-refresh')!;
  // Update the pickers, not the works or the teacher's selection. A new upload
  // can otherwise move checked items onto another page in the middle of a batch.
  function render(rows?: Station[]) {
    const counts = rows && new Map(rows.map(row => [String(row.id), row.assets]));
    refresh.hidden = !stations.options.some(item => choiceLabel(item, counts) !== item.label);
    root.render(<Scope stations={stations} groups={groups} students={students} counts={counts} />);
  }
  render(status.dataset.stations ? JSON.parse(status.dataset.stations) : undefined);
  status.addEventListener('stationchange', event => render((event as CustomEvent<Station[]>).detail));

  const selection = inbox.querySelector('#editor-selection');
  if (!selection) return;
  const boxes = Array.from(inbox.querySelectorAll<HTMLInputElement>('input[form="collaborative-inbox-batch"][name=asset_id]'));
  const singles = inbox.querySelectorAll<HTMLFieldSetElement>('.editor-single');
  const offset = /^#inbox-y-(\d+)$/.exec(location.hash);
  const restoreY = offset ? Number(offset[1]) : 0;
  createRoot(selection).render(<Selection boxes={boxes} singles={singles} restoreY={restoreY} />);

  // A native POST keeps its fragment across the 303. Only the scroll offset
  // travels with it; the server's return_to already holds the filters and page.
  inbox.addEventListener('submit', event => {
    const form = event.target;
    if (form instanceof HTMLFormElement && form.method === 'post') {
      const action = form.getAttribute('action')!.split('#')[0];
      form.setAttribute('action', `${action}#inbox-y-${Math.max(0, Math.round(window.scrollY))}`);
    }
  });
  if (offset) {
    history.replaceState(history.state, '', location.pathname + location.search);
    window.addEventListener('pageshow', () => {
      window.scrollTo({ top: restoreY, behavior: 'instant' });
    }, { once: true });
  }
}
