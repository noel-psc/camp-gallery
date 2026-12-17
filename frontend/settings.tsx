import { useEffect, useState } from 'react';
import { createRoot, hydrateRoot } from 'react-dom/client';
import { sectionFilter } from './section-filter';

type Stop = { node: HTMLDetailsElement; label: string };
const stops = new Map<string, Stop>();
for (const node of document.querySelectorAll<HTMLDetailsElement>('.course-book details[data-order]')) {
  stops.set(node.dataset.order!, { node, label: node.querySelector('[data-stop]')!.textContent! });
}

function StationSelector() {
  const [selected, setSelected] = useState(stops.keys().next().value ?? '');
  useEffect(() => {
    function visit() {
      const node = document.getElementById(location.hash.slice(1));
      if (!(node instanceof HTMLDetailsElement) || !node.dataset.order) return;
      setSelected(node.dataset.order);
      node.open = true;
      node.querySelector('summary')!.focus({ preventScroll: true });
      node.scrollIntoView({ behavior: 'instant', block: 'start' });
    }
    visit();
    window.addEventListener('hashchange', visit);
    return () => window.removeEventListener('hashchange', visit);
  }, []);
  if (stops.size < 4) return null;
  const target = stops.get(selected)!.node;
  return <>
    <select aria-label="选择站点" value={selected} onChange={event => setSelected(event.currentTarget.value)}>
      {Array.from(stops, ([order, stop]) => <option value={order} key={order}>{stop.label}</option>)}
    </select>
    <a href={`#${target.id}`} onClick={() => { target.open = true; }}>前往本站</a>
  </>;
}

function changed(field: HTMLInputElement | HTMLTextAreaElement) {
  if (field instanceof HTMLInputElement && field.type === 'checkbox') return field.checked !== field.defaultChecked;
  // A datetime-local input omits zero seconds when reading the live value.
  const saved = field.type === 'datetime-local' ? field.defaultValue.replace(/(:\d\d):00$/, '$1') : field.defaultValue;
  return field.value !== saved;
}

function useEditor(form: HTMLFormElement) {
  const [dirty, setDirty] = useState(false);
  const [note, setNote] = useState('');
  const [swap, setSwap] = useState('');
  useEffect(() => {
    const fields = Array.from(form.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('input:not([type=hidden]), textarea'));
    const name = form.querySelector<HTMLInputElement>('[name=title], [name=name]')!;
    const order = form.querySelector<HTMLInputElement>('[name=history_order]');
    const source = form.querySelector<HTMLInputElement>('[name=source_url]');
    const deadline = form.querySelector<HTMLInputElement>('[name=deadline]');
    const total = form.querySelector<HTMLInputElement>('[name=max_submit_mb]');
    const image = form.querySelector<HTMLInputElement>('[name=max_image_mb]');
    const video = form.querySelector<HTMLInputElement>('[name=max_video_mb]');
    function update() {
      const modified = fields.some(changed);
      setDirty(modified);
      const blank = !name.value.trim();
      const invalidLink = source && source.value && !/^https?:\/\/[^/\s]/i.test(source.value.trim());
      name.setCustomValidity(blank ? '请填写名称。' : '');
      source?.setCustomValidity(invalidLink ? '资料来源网址须以 http:// 或 https:// 开头。' : '');
      const other = order && changed(order) && stops.get(order.value);
      setSwap(other ? `将与「${other.label}」交换展示顺序。原有分组和链接不变。` : '');
      if (!modified) setNote('');
      else if (blank) setNote(name.validationMessage);
      else if (invalidLink) setNote(source!.validationMessage);
      else if (total && image && video && total.valueAsNumber < Math.max(image.valueAsNumber, video.valueAsNumber)) {
        setNote(`单个文件也不能超过单次总大小 ${total.value} MB。`);
      } else if (deadline && changed(deadline) && deadline.value) {
        setNote(`保存后截止时间为 ${deadline.value.replace('T', ' ')}（北京时间）。`);
      } else setNote('尚未保存');
    }
    function reset() {
      // The reset event precedes restoring the controls' default values.
      queueMicrotask(update);
    }
    update();
    form.addEventListener('input', update);
    form.addEventListener('reset', reset);
    window.addEventListener('pageshow', update);
    return () => {
      form.removeEventListener('input', update);
      form.removeEventListener('reset', reset);
      window.removeEventListener('pageshow', update);
    };
  }, [form]);
  useEffect(() => {
    if (!dirty) return;
    let submitting = false;
    function warn(event: BeforeUnloadEvent) {
      // Another edited row can still cancel the navigation.
      if (submitting) {
        submitting = false;
        return;
      }
      event.preventDefault();
      event.returnValue = true;
    }
    function submit(event: SubmitEvent) {
      submitting = !event.defaultPrevented;
    }
    window.addEventListener('beforeunload', warn);
    form.addEventListener('submit', submit);
    return () => {
      window.removeEventListener('beforeunload', warn);
      form.removeEventListener('submit', submit);
    };
  }, [form, dirty]);
  return { dirty, note, swap };
}

function SaveControls({ form, label, style }: { form: HTMLFormElement; label: string; style: string }) {
  const { dirty, note, swap } = useEditor(form);
  return <>
    <button type="submit" className={style} data-confirm={swap ? `${swap}确定保存吗？` : undefined}>{label}</button>
    {dirty && <>
      {form.dataset.editor !== 'individual' && <button className="settings-revert" type="reset">还原</button>}
      <span role="status">{swap || note}</span>
    </>}
  </>;
}

for (const slot of document.querySelectorAll<HTMLElement>('.course-book .settings-save')) {
  const button = slot.querySelector('button')!;
  hydrateRoot(slot, <SaveControls form={slot.closest('form')!} label={button.textContent!} style={button.className} />);
}
const navigator = document.getElementById('station-selector');
if (navigator) createRoot(navigator).render(<StationSelector />);
const activities = document.getElementById('activity-filter');
if (activities) sectionFilter(activities, '.activity-card', '搜索活动、学校或举办日期');
const groups = document.getElementById('group-filter');
if (groups) sectionFilter(groups, 'tbody tr', '搜索小组名称或组号');
