import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { hydrateRoot } from 'react-dom/client';
import { sectionFilter } from './section-filter';

type Course = { mode: string; groups: string; stations: string; map: boolean; noFinale: boolean };
type Selection = { grouped: boolean; inherited: boolean; roster: string; canKeep: boolean };
type Source = { task: string; prompts: boolean };

// Keep school, dates and typed tasks in the native form. Only a deliberate
// source change should replace the task, and returning to a source restores edits.
function useSelection(form: HTMLFormElement) {
  const [selection, setSelection] = useState<Selection>();
  useEffect(() => {
    const kind = form.querySelector<HTMLSelectElement>('[name=kind]')!;
    const config = form.querySelector<HTMLSelectElement>('[name=config_period]');
    const roster = form.querySelector<HTMLSelectElement>('[name=roster_period]');
    const task = form.querySelector<HTMLTextAreaElement>('[name=task]')!;
    const title = form.querySelector<HTMLInputElement>('[name=title][placeholder]');
    const defaultTitle = title?.placeholder;
    const defaultKind = Array.from(kind.options).find(option => option.defaultSelected)?.value ?? kind.options[0].value;
    const prompts = form.querySelector<HTMLInputElement>('[name=story_prompts]');
    const edits = new Map<string, Source>();
    let current = config?.value ?? '';
    function update() {
      const grouped = kind.value === 'collaborative';
      if (title) title.placeholder = kind.value === defaultKind ? defaultTitle! : '留空使用本期默认名称';
      if (prompts) prompts.disabled = grouped;
      if (config && prompts) {
        for (const option of config.options) {
          const mismatch = !!option.value && option.dataset.kind !== kind.value;
          option.hidden = mismatch;
          option.disabled = mismatch;
        }
        if (!config.selectedOptions[0] || config.selectedOptions[0].disabled) config.value = '';
        if (current !== config.value) {
          edits.set(current, { task: task.value, prompts: prompts.checked });
          current = config.value;
          const edited = edits.get(current);
          const source = config.selectedOptions[0].dataset;
          task.value = edited?.task ?? source.task!;
          prompts.checked = edited?.prompts ?? source.prompts === 'true';
          if (prompts.checked && !grouped) prompts.closest('details')!.open = true;
        }
      }
      setSelection({ grouped, inherited: !!config?.value, roster: roster?.value ?? '',
        canKeep: roster?.selectedOptions[0]?.dataset.kind === 'collaborative' });
    }
    update();
    const selectors = [kind, config, roster];
    for (const field of selectors) field?.addEventListener('change', update);
    return () => { for (const field of selectors) field?.removeEventListener('change', update); };
  }, [form]);
  return selection;
}

function CopyGroups({ canKeep }: { canKeep: boolean }) {
  const [keep, setKeep] = useState(false);
  return <>
    {canKeep && <label className="keep-groups"><input type="checkbox" name="copy_groups" value="1" checked={keep}
      onChange={event => setKeep(event.currentTarget.checked)} /> 同时沿用原组号</label>}
    <p className="roster-note" role="status">{keep ? '原组号超出本期组数时，请在开期后重新分组。' : '开期后，请先核对名单、补齐组号，再确认导入。'}</p>
  </>;
}

function CourseSetup({ form, initial, copySlot }: { form: HTMLFormElement; initial: Course; copySlot: HTMLElement | null }) {
  const selection = useSelection(form);
  const [course, setCourse] = useState(initial);
  const { mode, groups, stations, noFinale, map } = course;
  const custom = mode === 'custom';
  const minimum = custom && Number(groups) > 0 ? Number(groups) + Number(!noFinale) : 1;
  function choose(mode: string) {
    const noFinale = mode === 'groups';
    setCourse({ ...course, mode, noFinale,
      stations: mode === 'custom' ? String(Math.max(Number(stations), Number(groups) + 1)) : stations });
  }
  return <>
    <fieldset className="course-settings" disabled={selection && (!selection.grouped || selection.inherited)}>
      <legend>小组任务</legend>
      <label>组织方式<select name="course" value={mode} onChange={e => choose(e.currentTarget.value)}>
        <option value="groups">各组完成同一任务</option>
        <option value="custom">分站研学</option>
        <option value="history">长征路线 · 九组十站</option>
      </select></label>
      <div className="course-numbers">
        <label>小组数<input type="number" name="groups" value={groups} min="1" max="30" required
          disabled={selection && mode === 'history'} onChange={e => setCourse({ ...course, groups: e.currentTarget.value })} /></label>
        <label className="route-only">站点数<input type="number" name="stations" value={stations} min={selection ? minimum : 1} max="50" required
          disabled={selection && !custom} onChange={e => setCourse({ ...course, stations: e.currentTarget.value })} /></label>
      </div>
      <label className="route-only"><input type="checkbox" name="map" value="1" checked={map}
        disabled={selection && mode === 'groups'} onChange={e => setCourse({ ...course, map: e.currentTarget.checked })} /> 显示路线图</label>
      <label><input type="checkbox" name="no_finale" value="1" checked={noFinale}
        onChange={e => setCourse({ ...course, noFinale: e.currentTarget.checked })} /> 不设全营成果</label>
      {selection && custom && Number(groups) > 0 && <p role="status" className={Number(stations) < minimum ? 'danger' : ''}>
        每组一站{!noFinale && '，末站展示全营成果'}，至少需要 {minimum} 站。多出的站点只用于教学。
      </p>}
    </fieldset>
    {copySlot && selection?.grouped && selection.roster && createPortal(
      <CopyGroups key={selection.roster} canKeep={selection.canKeep} />, copySlot)}
  </>;
}

for (const slot of document.querySelectorAll<HTMLElement>('.course-slot')) {
  const form = slot.closest('form')!;
  const field = (name: string) => slot.querySelector<HTMLInputElement>(`input[name=${name}]`)!;
  const initial = {
    mode: slot.querySelector('select')!.value, groups: field('groups').value, stations: field('stations').value,
    map: field('map').checked, noFinale: field('no_finale').checked,
  };
  hydrateRoot(slot, <CourseSetup form={form} initial={initial} copySlot={form.querySelector<HTMLElement>('.roster-copy')} />);
}

function PeriodTask({ period, previous, initial, hints }: {
  period: string; previous: string; initial: string; hints?: boolean;
}) {
  const [task, setTask] = useState(initial);
  const [prompts, setPrompts] = useState(hints);
  const clearing = previous.trim() && !task.trim();
  return <>
    <label>{`第${period}期任务`}<textarea name="task" rows={3} maxLength={2000} value={task}
      onChange={event => setTask(event.currentTarget.value)} /></label>
    {prompts !== undefined && <label className="story-choice"><input type="checkbox" name="story_prompts" value="1"
      checked={prompts} onChange={event => setPrompts(event.currentTarget.checked)} /> 在学生空间提供古风故事创作提示词</label>}
    <button className="button button-soft" data-confirm={clearing ? `保存后，第${period}期学生将看不到原任务。确定清空吗？` : undefined}>保存本期任务</button>
  </>;
}

for (const slot of document.querySelectorAll<HTMLElement>('.period-task')) {
  const period = slot.closest('form')!.querySelector<HTMLInputElement>('[name=number]')!.value;
  const field = slot.querySelector('textarea')!;
  hydrateRoot(slot, <PeriodTask period={period} previous={field.defaultValue} initial={field.value}
    hints={slot.querySelector<HTMLInputElement>('[name=story_prompts]')?.checked} />);
}

function fileProblem(file: File, limit: number, extensions: string[]) {
  const name = file.name.trim();
  const ext = name.slice(name.lastIndexOf('.')).toLowerCase();
  if (!extensions.includes(ext)) return '文件格式不支持，请按下方格式重新选择。';
  if (new TextEncoder().encode(name).length > 255) return '文件名过长，请缩短后重新选择。';
  if (!file.size) return '文件内容为空，请重新选择。';
  const max = ext === '.geojson' ? Math.min(8, limit) : limit;
  return file.size > max * 1024 * 1024 ? `这份资料超过 ${max} MB，请压缩后重新选择。` : '';
}

function MaterialTransfer({ form }: { form: HTMLFormElement }) {
  const [upload, setUpload] = useState({ error: '', info: '' });
  const [pending, setPending] = useState(false);
  useEffect(() => {
    const input = form.querySelector<HTMLInputElement>('#material-file')!;
    const category = form.querySelector<HTMLSelectElement>('#material-category')!;
    const extensions = input.accept.split(',');
    function update() {
      const file = input.files?.[0];
      const error = file ? fileProblem(file, Number(form.dataset.limit), extensions) : '';
      input.setCustomValidity(error);
      setUpload({ error, info: file ? `${file.name}（${Math.ceil(file.size / 1024)} KB）将放入「${category.selectedOptions[0].text}」。` : '' });
      setPending(false);
    }
    function submit(event: SubmitEvent) {
      if (!event.defaultPrevented) setPending(true);
    }
    update();
    form.addEventListener('change', update);
    form.addEventListener('submit', submit);
    window.addEventListener('pageshow', update);
    return () => {
      form.removeEventListener('change', update);
      form.removeEventListener('submit', submit);
      window.removeEventListener('pageshow', update);
    };
  }, [form]);
  return <>
    <button className="button" type="submit" disabled={!!upload.error || pending}>{pending ? '正在上传…' : '上传资料'}</button>
    {upload.error ? <p role="alert" className="danger">{upload.error}</p> : upload.info && <p role="status">{upload.info}</p>}
  </>;
}

const upload = document.querySelector<HTMLElement>('.material-transfer');
if (upload) hydrateRoot(upload, <MaterialTransfer form={upload.closest('form')!} />);
const materials = document.getElementById('materials-filter');
if (materials) sectionFilter(materials, '.materials-shelf li', '搜索文件名或上传日期');
const projects = document.getElementById('project-filter');
if (projects) sectionFilter(projects, '.project-link', '搜索项目名或最近一期的学校');
const periods = document.getElementById('period-filter');
if (periods) sectionFilter(periods, '.period-line', '搜索学校、期次或举办日期');
