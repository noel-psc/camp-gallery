import { useCallback, useLayoutEffect, useRef, useState } from 'react';

type Result = { ok: true; redirect: string } | { ok: false; error: string; code: string };
type Issue = { text: string; review: boolean };

// Do not navigate on validation, conflict, session expiry, timeout or lost
// responses. A retry always uses the original version; never silently rebase.
export function usePublication(form: HTMLFormElement, dirty = false, withdraw?: HTMLFormElement | null) {
  const [pending, setPending] = useState('');
  const [withdrawn, setWithdrawn] = useState(false);
  const [issue, setIssue] = useState<Issue>();
  const busy = useRef(false);
  const protect = dirty || !!pending;
  const warnBeforeLeaving = useCallback((event: BeforeUnloadEvent) => {
    // The live stream removes the editor when this teacher loses access.
    if (!form.isConnected) return;
    event.preventDefault();
    event.returnValue = true;
  }, [form]);
  useLayoutEffect(() => {
    if (!protect) return;
    window.addEventListener('beforeunload', warnBeforeLeaving);
    return () => window.removeEventListener('beforeunload', warnBeforeLeaving);
  }, [protect, warnBeforeLeaving]);

  useLayoutEffect(() => {
    async function submit(event: SubmitEvent) {
      if (event.defaultPrevented) return;
      event.preventDefault();
      const button = event.submitter;
      if (busy.current || withdrawn || !(button instanceof HTMLButtonElement)) return;
      const target = event.currentTarget as HTMLFormElement;
      const body = new URLSearchParams();
      for (const [key, value] of new FormData(target)) body.append(key, String(value));
      body.append(button.name, button.value);
      busy.current = true;
      setPending(button.name === 'add_asset_id' ? 'save_draft' : button.value);
      setIssue(undefined);
      const controller = new AbortController();
      const timeout = window.setTimeout(() => controller.abort(), 30000);
      try {
        const response = await fetch(target.getAttribute('action')!, {
          method: 'POST', body, signal: controller.signal, headers: { Accept: 'application/json' },
        });
        if (response.redirected || response.status === 401) {
          setIssue({ text: '登录状态已变更。请在新标签页登录并核对最新版本。', review: true });
        } else {
          const result: Result = await response.json();
          if (!form.isConnected) return;
          if (result.ok) {
            if (!response.ok || !result.redirect) throw new Error('Missing publication redirect');
            if (target === withdraw && dirty) {
              // Withdrawal invalidates the draft revision. Keep the local text
              // available for comparison instead of navigating or overwriting.
              setWithdrawn(true);
              setIssue({ text: '已撤回公开展示。草稿版本已变更，请在新标签页打开最新草稿，再合并修改。', review: true });
            } else {
              window.removeEventListener('beforeunload', warnBeforeLeaving);
              window.location.assign(result.redirect);
              return;
            }
          } else if (response.status === 409) {
            setIssue({
              text: button.value === 'withdraw' ? '公开版已经变更，未撤回。请先核对最新公开版。'
                : '草稿版本或素材已经变更，本次操作未生效。请在新标签页核对最新草稿，再合并修改。',
              review: true,
            });
          } else {
            setIssue({ text: result.error, review: response.status === 403 || response.status === 404 });
          }
        }
      } catch {
        setIssue({ text: '没有收到服务器确认。请先在新标签页核对结果，如未生效再重试。', review: true });
      } finally {
        window.clearTimeout(timeout);
      }
      busy.current = false;
      setPending('');
    }
    function restore(event: PageTransitionEvent) {
      if (event.persisted && busy.current && form.isConnected) location.reload();
    }
    form.addEventListener('submit', submit);
    withdraw?.addEventListener('submit', submit);
    window.addEventListener('pageshow', restore);
    return () => {
      form.removeEventListener('submit', submit);
      withdraw?.removeEventListener('submit', submit);
      window.removeEventListener('pageshow', restore);
    };
  }, [form, withdraw, dirty, withdrawn, warnBeforeLeaving]);

  return { pending, issue, withdrawn };
}

export function Feedback({ issue, url, dirty }: { issue?: Issue; url: string; dirty?: boolean }) {
  const message = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => { if (issue) message.current?.focus(); }, [issue]);
  if (!issue) return null;
  return <div className="editor-warning" role="alert" tabIndex={-1} ref={message}>
    {issue.text}{dirty && ' 你的修改还在本页，离开前请先保留需要的内容。'}{' '}
    {issue.review && <a href={url} target="_blank" rel="noopener">在新标签页查看最新版本</a>}
  </div>;
}

export type Action = { label: string; confirm: string; disabled: boolean };

export function readAction(button: HTMLButtonElement): Action {
  return { label: button.textContent!, confirm: button.dataset.confirm!, disabled: button.disabled };
}

export function PublishButton({ action, pending, withdraw = false, disabled = false }: {
  action: Action; pending: string; withdraw?: boolean; disabled?: boolean;
}) {
  const value = withdraw ? 'withdraw' : 'publish';
  return <button type="submit" name="action" value={value} data-confirm={action.confirm} disabled={disabled || action.disabled || !!pending}
    className={withdraw ? 'collaborative-text-btn editor-danger' : 'collaborative-btn collaborative-btn-soft'}>
    {pending === value ? (withdraw ? '正在撤回…' : '正在发布…') : action.label}
  </button>;
}

export function SnapshotAction({ form, action, withdraw }: { form: HTMLFormElement; action: Action; withdraw: boolean }) {
  const { pending, issue } = usePublication(form);
  return <>
    <Feedback issue={issue} url={form.getAttribute('action')!} />
    <PublishButton action={action} pending={pending} withdraw={withdraw} />
  </>;
}
