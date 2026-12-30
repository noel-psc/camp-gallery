import { useState } from 'react';
import { createPortal } from 'react-dom';
import { createRoot } from 'react-dom/client';
import { dismissMenu } from './menu';

const legacyMenu = document.querySelector<HTMLDetailsElement>('.teacher-more');
if (legacyMenu) {
  dismissMenu(legacyMenu);
  window.addEventListener('pageshow', () => { legacyMenu.open = false; });
}

const sidebar = document.getElementById('admin-sidebar');
const backdrop = document.getElementById('admin-backdrop');
const toggle = document.getElementById('admin-menu-toggle');
if (sidebar && backdrop && toggle) {
  const setOpen = (open: boolean) => {
    sidebar.classList.toggle('open', open);
    backdrop.classList.toggle('open', open);
    backdrop.hidden = !open;
    toggle.setAttribute('aria-expanded', String(open));
  };
  toggle.addEventListener('click', () => setOpen(!sidebar.classList.contains('open')));
  backdrop.addEventListener('click', () => setOpen(false));
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && sidebar.classList.contains('open')) {
      setOpen(false);
      toggle.focus();
    }
  });
  window.addEventListener('pageshow', () => setOpen(false));
}

type Group = { number: string; label: string };
function GroupPreference({ groups, storageKey }: { groups: Group[]; storageKey: string }) {
  const [selected, setSelected] = useState(() => {
    try {
      const no = localStorage.getItem(storageKey);
      return groups.find(group => group.number === no);
    } catch { return undefined; }
  });
  const [temporary, setTemporary] = useState(false);
  const summary = document.getElementById('group-preference');
  function change(number: string) {
    setSelected(groups.find(group => group.number === number));
    try {
      if (number) localStorage.setItem(storageKey, number);
      else localStorage.removeItem(storageKey);
      setTemporary(false);
    } catch { setTemporary(true); }
    window.dispatchEvent(new CustomEvent('camp:group-lock', { detail: number }));
  }
  return <>
    <label htmlFor="collaborative-group-lock">锁定本组</label>
    <select id="collaborative-group-lock" value={selected?.number ?? ''} onChange={event => change(event.target.value)}>
      <option value="">每次手动选择</option>
      {groups.map(group => <option key={group.number} value={group.number}>{group.label}</option>)}
    </select>
    {temporary && <span role="status">此设置仅在当前页面生效。</span>}
    {summary && selected && createPortal(<div className="locked-group">
      <span>代传默认选用{selected.label}</span>
      <button type="button" onClick={() => change('')}>取消锁定</button>
    </div>, summary)}
  </>;
}
const picker = document.getElementById('group-preference-picker');
if (picker) {
  const options = picker.querySelector('template')!.content.querySelectorAll('option');
  const groups = Array.from(options, option => ({ number: option.value, label: option.text }));
  createRoot(picker).render(<GroupPreference groups={groups} storageKey={`collaborative_locked_group_${picker.dataset.campaign}`} />);
}

// On a classroom LAN the clipboard API may be unavailable.
async function copyLink(value: string) {
  try {
    await navigator.clipboard.writeText(value);
    return true;
  } catch {
    const field = document.createElement('textarea');
    field.className = 'collaborative-sr-only';
    field.readOnly = true;
    field.value = value;
    document.body.append(field);
    try {
      field.focus({ preventScroll: true });
      field.select();
      return document.execCommand('copy');
    } catch { return false; }
    finally { field.remove(); }
  }
}
document.addEventListener('click', async event => {
  const button = event.target instanceof Element && event.target.closest<HTMLElement>('[data-copy-text]');
  if (!button || !button.dataset.copyText) return;
  const copied = await copyLink(button.dataset.copyText);
  const status = document.getElementById(button.dataset.copyStatus ?? '');
  if (status) {
    status.textContent = copied ? '已复制链接' : `请手动复制：${button.dataset.copyText}`;
    status.hidden = false;
  }
});
