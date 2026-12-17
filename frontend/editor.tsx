import { useLayoutEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { mountInbox } from './editor/inbox';
import { type Action, Feedback, PublishButton, readAction, SnapshotAction, usePublication } from './editor/publication';

type Entry = {
  id: string;
  kind: string;
  title: string;
  byline: string;
  body?: string;
  caption: string;
  role: string;
  savedCaption: string;
  savedRole: string;
};

type Draft = {
  form: HTMLFormElement;
  items: Entry[];
  roles: { value: string; label: string }[];
  fields: HTMLFieldSetElement;
  inputs: NodeListOf<HTMLInputElement | HTMLTextAreaElement>;
  cover: string;
  savedCover: string;
  campaign: string;
  limits: { images: number; videos: number } | null;
  publish: Action | null;
  withdraw: HTMLFormElement | null;
  candidates: HTMLFieldSetElement;
};

// The SSR form is also the data source. Preserve what the teacher has already
// typed while the module was loading, separately from the server defaults.
function readDraft(root: HTMLElement, form: HTMLFormElement): Draft {
  const items = Array.from(root.querySelectorAll<HTMLElement>('[data-draft-row]'), row => {
    const caption = row.querySelector<HTMLInputElement>('input[name^=item_caption_]')!;
    const role = row.querySelector<HTMLSelectElement>('select[name^=item_role_]');
    return {
      id: row.querySelector<HTMLInputElement>('[name=item_asset_id]')!.value,
      kind: row.querySelector<HTMLElement>('[data-kind]')!.dataset.kind!,
      title: row.querySelector('[data-title]')!.lastChild!.textContent!.trim(),
      byline: row.querySelector('[data-byline]')!.textContent!,
      body: row.querySelector('[data-body]')?.textContent ?? undefined,
      caption: caption.value, savedCaption: caption.defaultValue,
      role: role?.value ?? 'gallery',
      savedRole: role?.querySelector<HTMLOptionElement>('[selected]')?.value ?? 'gallery',
    };
  });
  const roles = Array.from(root.querySelector<HTMLSelectElement>('select[name^=item_role_]')?.options ?? [],
    option => ({ value: option.value, label: option.text }));
  const publish = root.querySelector<HTMLButtonElement>('button[value=publish]');
  const fields = form.querySelector<HTMLFieldSetElement>('#editor-fields')!;
  return {
    form, items, roles, fields,
    inputs: fields.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('input[type=text],textarea'),
    cover: root.querySelector<HTMLInputElement>('input[name=cover_asset_id]:checked')?.value ?? '',
    savedCover: root.querySelector<HTMLInputElement>('input[name=cover_asset_id][checked]')?.value ?? '',
    campaign: root.dataset.campaign!,
    limits: root.dataset.images === undefined ? null : { images: Number(root.dataset.images), videos: Number(root.dataset.videos) },
    publish: publish && readAction(publish),
    withdraw: document.querySelector<HTMLFormElement>('#withdraw-form'),
    candidates: document.querySelector<HTMLFieldSetElement>('#editor-candidates')!,
  };
}

function DraftMaterial({ item, campaign, number }: { item: Entry; campaign: string; number: number }) {
  const file = `/admin/collaborative/assets/${item.id}/file?campaign=${campaign}`;
  return <div className="editor-asset" data-kind={item.kind}>
    {item.kind === 'image' && <a href={file} target="_blank" rel="noopener" aria-label="查看原图"
      data-lightbox-src={file} data-lightbox-caption={item.title}>
      <img src={`${file}&size=preview`} loading="lazy" alt={item.title} />
    </a>}
    <div>
      <strong><span data-draft-num>{number}.</span> {item.title}</strong>
      <div className="editor-detail">{item.byline}</div>
      {item.kind === 'note' && <details><summary>查看文字</summary><p>{item.body}</p></details>}
      {item.kind === 'video' && <a href={file} target="_blank" rel="noopener">查看视频</a>}
      {item.kind === 'doc' && <a href={`${file}&download=1`} download>下载 Word 文档</a>}
    </div>
  </div>;
}

function DraftEditor({ draft }: { draft: Draft }) {
  const { form, fields, inputs, candidates, limits, withdraw } = draft;
  const [items, setItems] = useState<Entry[]>(draft.items);
  const [cover, setCover] = useState(draft.cover);
  const [removed, setRemoved] = useState<{ item: Entry; index: number; cover: boolean }>();
  const [announcement, setAnnouncement] = useState('');
  const focusNext = useRef<string | null>(null);
  const textChanged = () => {
    for (const field of inputs) if (field.value !== field.defaultValue) return true;
    return false;
  };
  const [changedText, setChangedText] = useState(textChanged);
  const dirty = changedText || cover !== draft.savedCover || items.length !== draft.items.length || items.some((item, i) =>
    item.id !== draft.items[i].id || item.caption !== item.savedCaption || item.role !== item.savedRole);
  const { pending, issue, withdrawn } = usePublication(form, dirty, withdraw);
  const busy = !!pending;
  let images = 0;
  let videos = 0;
  for (const item of items) {
    if (item.kind === 'image') images++;
    if (item.kind === 'video') videos++;
  }
  const overLimit = limits && (images > limits.images || videos > limits.videos);

  useLayoutEffect(() => {
    const check = () => setChangedText(textChanged());
    fields.addEventListener('input', check);
    fields.addEventListener('change', check);
    return () => {
      fields.removeEventListener('input', check);
      fields.removeEventListener('change', check);
    };
  }, [fields, inputs]);

  useLayoutEffect(() => {
    fields.disabled = busy;
    candidates.disabled = busy || withdrawn || !!fields.querySelector('input[required][type=checkbox]');
    if (withdraw?.isConnected) {
      withdraw.querySelector('button')!.disabled = busy;
      document.getElementById('editor-public')!.hidden = withdrawn;
    }
  }, [busy, withdrawn, fields, candidates, withdraw]);

  // Only removing or restoring an item changes membership on this page.
  useLayoutEffect(() => {
    const chosen = new Set<string>();
    for (const item of items) chosen.add(item.id);
    for (const button of candidates.querySelectorAll<HTMLButtonElement>('button[name=add_asset_id]')) {
      const included = chosen.has(button.value);
      button.disabled = included;
      const label = included ? '已在草稿中' : '加入草稿并保存';
      if (button.textContent !== label) button.textContent = label;
    }
  }, [items.length, candidates]);

  useLayoutEffect(() => {
    if (focusNext.current) {
      document.getElementById(focusNext.current)?.focus();
      focusNext.current = null;
    }
  }, [items]);

  function update(index: number, patch: Partial<Pick<Entry, 'role' | 'caption'>>) {
    const next = items.slice();
    next[index] = { ...next[index], ...patch };
    setItems(next);
  }

  function move(index: number, step: number) {
    const target = index + step;
    const next = items.slice();
    [next[target], next[index]] = [next[index], next[target]];
    setItems(next);
    const item = items[index];
    const direction = target === 0 || (step > 0 && target < items.length - 1) ? 'down' : 'up';
    focusNext.current = `item-${item.id}-${direction}`;
    setAnnouncement(`已把《${item.title}》移到第 ${target + 1} 位`);
  }

  function remove(item: Entry, index: number) {
    setRemoved({ item, index, cover: cover === item.id });
    if (cover === item.id) setCover('');
    setItems(items.filter(entry => entry.id !== item.id));
    setAnnouncement(`已从草稿移除《${item.title}》，原作仍保留在作品页`);
    focusNext.current = 'undo-removal';
  }

  function undo() {
    if (!removed) return;
    const next = items.slice();
    next.splice(removed.index, 0, removed.item);
    setItems(next);
    if (removed.cover && !cover) setCover(removed.item.id);
    setRemoved(undefined);
    setAnnouncement(`已恢复《${removed.item.title}》`);
    focusNext.current = `item-${removed.item.id}-caption`;
  }

  return <>
    <h3>草稿素材（{items.length} 件）</h3>
    {limits && <p className={overLimit ? 'editor-warning' : 'editor-detail'}>
      公开上限：图片 {images} / {limits.images} 张，视频 {videos} / {limits.videos} 段。{overLimit && '已超出上限，仍可保存草稿。'}
    </p>}
    {!!images && !cover && <p className="editor-detail">未指定封面时，用第一张图片。</p>}
    <fieldset id="collaborative-draft-items-list" disabled={busy}>
      {items.map((item, index) => <div key={item.id} className="editor-item" data-draft-row role="group" aria-label={`第 ${index + 1} 件：${item.title}`}>
        <input type="hidden" name="item_asset_id" value={item.id} />
        <DraftMaterial item={item} number={index + 1} campaign={draft.campaign} />
        <div className="editor-row-actions">
          {item.kind === 'image' && <label className="editor-choice"><input type="radio" name="cover_asset_id" value={item.id}
            checked={item.id === cover} onChange={() => setCover(item.id)} /> 设为封面</label>}
          <button type="button" id={`item-${item.id}-up`} data-draft-up className="collaborative-btn collaborative-btn-soft"
            disabled={index === 0} onClick={() => move(index, -1)}>上移</button>
          <button type="button" id={`item-${item.id}-down`} data-draft-down className="collaborative-btn collaborative-btn-soft"
            disabled={index === items.length - 1} onClick={() => move(index, 1)}>下移</button>
          <button type="button" data-draft-remove className="collaborative-text-btn editor-danger" onClick={() => remove(item, index)}>移除</button>
        </div>
        {draft.roles.length ? <select name={`item_role_${item.id}`} aria-label="全营展示板块" value={item.role}
          onChange={event => update(index, { role: event.target.value })}>
          {draft.roles.map(role => <option key={role.value} value={role.value}>{role.label}</option>)}
        </select> : <input type="hidden" name={`item_role_${item.id}`} value="gallery" />}
        <label>素材说明（选填）<input type="text" id={`item-${item.id}-caption`} name={`item_caption_${item.id}`} maxLength={300}
          value={item.caption} onChange={event => update(index, { caption: event.target.value })} /></label>
      </div>)}
      {!items.length && <p>还没选素材，也可以只写文字。</p>}
    </fieldset>
    <div className="editor-save">
      <Feedback issue={issue} dirty={dirty} url={form.getAttribute('action')!} />
      <div className="editor-line">
        <span role="status" id="editor-save-status">{pending === 'withdraw' ? '正在撤回…' : pending === 'publish' ? '正在发布…'
          : busy ? '正在保存…' : dirty ? '有未保存的修改' : '已保存'}</span>
        <span className="collaborative-sr-only" role="status">{announcement}</span>
        {removed && <button type="button" id="undo-removal" className="collaborative-text-btn" disabled={busy} onClick={undo}>撤销上次移除</button>}
      </div>
      <div className="editor-actions">
        <button type="submit" className="collaborative-btn" name="action" value="save_draft" disabled={busy || withdrawn}>保存草稿</button>
        <button type="submit" className="collaborative-btn collaborative-btn-soft" name="action" value="save_and_preview" disabled={busy || withdrawn}>保存并预览</button>
        {draft.publish && <PublishButton action={draft.publish} pending={pending} disabled={withdrawn || !!overLimit} />}
      </div>
    </div>
  </>;
}

const inbox = document.getElementById('editor-inbox');
if (inbox) mountInbox(inbox);
const operations = document.getElementById('editor-operations');
if (operations) {
  const form = operations.closest('form')!;
  const view = operations.dataset.mode === 'edit'
    ? <DraftEditor draft={readDraft(operations, form)} />
    : <SnapshotAction form={form} action={readAction(operations.querySelector('button')!)} withdraw={operations.dataset.mode === 'withdraw'} />;
  createRoot(operations).render(view);
}
