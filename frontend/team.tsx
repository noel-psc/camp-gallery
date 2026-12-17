import { useEffect, useRef, useState } from 'react';
import { hydrateRoot } from 'react-dom/client';
import { sectionFilter } from './section-filter';

type Teacher = { account: string; label: string; search: string };
type Action = { label: string; style: string; confirm?: string };
type Assignment = {
  action: Action;
  exact: boolean;
  owner: boolean;
  current: string;
  members: Set<string>;
  value: string;
};

// The server limits this list to the teachers visible to the signed-in user.
const directory = document.querySelector<HTMLDataListElement>('#teacher-names')!;
const teachers: Teacher[] = Array.from(directory.options, option => ({
  account: option.value, label: option.text, search: option.text.toLowerCase(),
}));
const encoder = new TextEncoder();
function validAccount(name: string) {
  return /^[\p{L}\p{N}_.@-]+$/u.test(name) && name.toLowerCase() !== 'admin' && encoder.encode(name).length <= 48;
}

function RoleChoice({ action, exact, owner, current, members, value }: Assignment) {
  const [ready, setReady] = useState(false);
  const [input, setInput] = useState(value);
  const [selected, select] = useState<Teacher>();
  const submit = useRef<HTMLButtonElement>(null);
  const account = input.trim();
  const query = account.toLowerCase();
  const assigned = (name: string) => owner ? current === name : members.has(name);
  const matches = ready && query && !selected
    ? teachers.filter(t => !assigned(t.account) && t.search.includes(query)) : [];
  const byAccount = exact && validAccount(account) && !assigned(account);
  const confirm = selected && action.confirm ? `新负责人：${selected.label}。${action.confirm}` : action.confirm;
  useEffect(() => setReady(true), []);
  useEffect(() => { if (selected) submit.current?.focus(); }, [selected]);
  return <>
    <input type="search" name="username" list={ready ? undefined : 'teacher-names'} required maxLength={48} autoComplete="off"
      placeholder="搜索姓名或账号" aria-label={`搜索${owner ? '负责人' : '助教'}姓名或账号`}
      value={input} onChange={e => { setInput(e.currentTarget.value); select(undefined); }} />
    <div className="team-matches" aria-live="polite">
      {ready && query && (selected ? <span>已选：{selected.label}{owner && members.has(selected.account) && '，将从助教改为负责人'}</span> : <>
        {matches.map(teacher => <button key={teacher.account} type="button" onClick={() => {
          setInput(teacher.account);
          select(teacher);
        }}>{teacher.label}</button>)}
        {byAccount ? <p>不选教师时，按完整账号「{account}」添加。</p> :
          !matches.length && <p>{assigned(account) ? '这位教师已在本期任职。' : '没有匹配的可选教师，请核对姓名、账号或本期分工。'}</p>}
      </>)}
    </div>
    <button ref={submit} type="submit" className={action.style} data-confirm={confirm}
      disabled={ready && !selected && !byAccount}>{action.label}</button>
  </>;
}

function readAction(slot: HTMLElement): Action {
  const button = slot.querySelector('button')!;
  return { label: button.textContent!, style: button.className, confirm: button.dataset.confirm };
}

for (const period of document.querySelectorAll<HTMLElement>('.team-period')) {
  const members = new Set(Array.from(period.querySelectorAll<HTMLElement>('[data-username]'), el => el.dataset.username!));
  for (const slot of period.querySelectorAll<HTMLElement>('.role-choice')) {
    const form = slot.closest('form')!;
    const owner = !!form.querySelector('[name=action][value=owner]');
    const current = form.closest('section')!.querySelector<HTMLElement>('[data-username]')?.dataset.username ?? '';
    hydrateRoot(slot, <RoleChoice action={readAction(slot)} exact={form.hasAttribute('data-exact-account')}
      owner={owner} members={members} current={current} value={slot.querySelector('input')!.value} />);
  }
}

// Byte limits differ from a text input's maxlength. Never retain credentials in state.
function AccountAction({ action, form }: { action: Action; form: HTMLFormElement }) {
  const [error, setError] = useState('');
  useEffect(() => {
    const account = form.querySelector<HTMLInputElement>('[name=username]:not([type=hidden])');
    const secret = form.querySelector<HTMLInputElement>('[autocomplete^="new-"]')!;
    function validate() {
      const accountError = account?.value && !validAccount(account.value.trim()) ? '账号最多 48 字节，不能使用 admin、空格或其他特殊符号。' : '';
      const bytes = encoder.encode(secret.value).length;
      const secretError = bytes && (bytes < 12 || bytes > 128 || !secret.value.trim()) ? '密码须为 12 至 128 字节，不能全为空格。' : '';
      account?.setCustomValidity(accountError);
      secret.setCustomValidity(secretError);
      setError(accountError || secretError);
    }
    form.addEventListener('input', validate);
    return () => form.removeEventListener('input', validate);
  }, [form]);
  return <>
    <button className={action.style} type="submit" data-confirm={action.confirm}>{action.label}</button>
    {error && <span className="danger" role="status">{error}</span>}
  </>;
}

for (const slot of document.querySelectorAll<HTMLElement>('.account-action')) {
  hydrateRoot(slot, <AccountAction form={slot.closest('form')!} action={readAction(slot)} />);
}

function ReusePicker({ options, initial, preview }: {
  options: { value: string; label: string }[]; initial: string; preview: HTMLElement | null;
}) {
  const [period, setPeriod] = useState(initial);
  useEffect(() => {
    if (preview) preview.hidden = period !== preview.dataset.from;
  }, [period, preview]);
  return <>
    <select name="from_period" aria-label="选择往期分工" value={period} onChange={event => setPeriod(event.currentTarget.value)}>
      {options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>
    <button className="button button-soft">预览分工</button>
  </>;
}

const reuse = document.querySelector<HTMLElement>('.reuse-picker');
if (reuse) {
  const sources = reuse.querySelector('select')!;
  const options = Array.from(sources.options, o => ({ value: o.value, label: o.textContent! }));
  hydrateRoot(reuse, <ReusePicker initial={sources.value} options={options} preview={document.querySelector<HTMLElement>('.team-preview')} />);
}
const accounts = document.getElementById('account-filter');
if (accounts) sectionFilter(accounts, '.team-account', '搜索姓名或登录账号', 'account-search');
const scope = document.getElementById('team-filter');
if (scope) sectionFilter(scope, '.team-period', '搜索项目、学校或举办日期');
