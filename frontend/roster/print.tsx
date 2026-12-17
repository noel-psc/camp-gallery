import { useEffect, useRef, useState } from 'react';

type Pupil = { name: string; className: string; code: string; href: string };

// Individual rows are server-rendered. Read the visible selection only when the
// teacher requests a printout, not a second copy of the entire class on load.
function individualRows(): Pupil[] {
  return Array.from(document.querySelectorAll<HTMLTableRowElement>('.students-table tbody tr'), row => ({
    name: row.querySelector('strong')!.textContent!,
    code: row.querySelector('small')!.textContent!,
    className: row.cells[1].textContent!,
    href: row.querySelector<HTMLAnchorElement>('a[href^="/s/"]')!.pathname,
  }));
}

type PrintCheck = { checkURL: string; version: string };

function PrintSheet({ students, collaborative, checkURL, version }: PrintCheck & { students: readonly Pupil[]; collaborative: boolean }) {
  const [phase, setPhase] = useState<'preview' | 'ready' | 'print' | 'stale' | 'error'>('preview');
  const sheet = useRef<HTMLElement>(null);
  const authorized = useRef(false);
  const [loaded, setLoaded] = useState(0);
  const [failed, setFailed] = useState(false);
  const [title] = useState(() => document.querySelector<HTMLElement>('.roster')!.dataset.period!);
  const received = useRef(0);
  const ready = !failed && loaded === students.length;
  const batchEnd = phase === 'preview' ? 0 : Math.min(loaded + 8, students.length);
  const path = collaborative ? '/admin/collaborative/qr/' : '/admin/qr/';
  // Check both before fetching images and at the last click. Live events can
  // arrive late or not at all while the browser reconnects.
  useEffect(() => {
    if (phase !== 'preview' && phase !== 'print') return;
    const controller = new AbortController();
    async function check() {
      try {
        const response = await fetch(checkURL, { method: 'HEAD', signal: controller.signal,
          headers: { Accept: 'application/json', 'X-Roster-Version': version } });
        if (controller.signal.aborted || !sheet.current?.isConnected) return;
        if (response.redirected || response.status !== 204) {
          setPhase(response.status === 409 ? 'stale' : 'error');
          return;
        }
        setPhase('ready');
        if (phase === 'print') {
          authorized.current = true;
          try {
            window.print();
          } finally {
            authorized.current = false;
          }
        }
      } catch {
        if (!controller.signal.aborted) setPhase('error');
      }
    }
    void check();
    return () => controller.abort();
  }, [phase, checkURL, version]);

  // Browser menu / keyboard printing cannot wait for an asynchronous check.
  useEffect(() => {
    const section = sheet.current;
    if (!section || !ready) return;
    const before = () => { if (!authorized.current) section.dataset.ready = 'false'; };
    const after = () => { section.dataset.ready = 'true'; };
    window.addEventListener('beforeprint', before);
    window.addEventListener('afterprint', after);
    return () => {
      window.removeEventListener('beforeprint', before);
      window.removeEventListener('afterprint', after);
    };
  }, [ready]);

  if (phase === 'stale' || phase === 'error') return <p role="alert" className="roster-error">
    {phase === 'stale' ? '学生名单有变，请更新名单后重新打开打印预览。' : '未能核对学生信息，请刷新名单后重试。'}
  </p>;
  return <section ref={sheet} className="roster-print" aria-label="个人码打印预览" data-ready={ready}>
    <div className="roster-row">
      <strong>{title}，共 {students.length} 人</strong>
      <button type="button" className="roster-primary" disabled={!ready || phase !== 'ready'} onClick={() => setPhase('print')}>打印这 {students.length} 人的二维码</button>
    </div>
    {failed ? <p role="alert" className="roster-error">二维码未能全部加载。请刷新名单，核对学生后重新打开打印预览。</p> :
      <p role="status">{phase !== 'ready' ? '正在核对学生信息…' : ready ? '请用上方打印按钮核对名单后打印。个人码请按姓名单独分发。' : `正在加载二维码，已收到 ${loaded} 张。`}</p>}
    <div className="roster-codes">
      {students.map((student, index) => index < batchEnd && <figure key={student.href}>
        <img width="128" height="128" alt={`${student.name}的个人二维码`}
          src={path + student.href.slice(student.href.lastIndexOf('/') + 1)}
          onLoad={() => { if (++received.current === batchEnd) setLoaded(batchEnd); }} onError={() => setFailed(true)} />
        <figcaption><strong>{student.name}</strong> {student.code}<br />{student.className}<br />{title}</figcaption>
      </figure>)}
    </div>
  </section>;
}

export function RosterDownloads({ disabled, rows, qrURL, count, checkURL, version }: PrintCheck & {
  disabled: boolean; rows?: readonly Pupil[]; qrURL: string; count: number;
}) {
  const [sheet, setSheet] = useState<{ students: readonly Pupil[]; version: string } | null>(null);
  return <details className="downloads" onToggle={event => { if (!event.currentTarget.open) setSheet(null); }}>
    <summary>导出与打印</summary>
    <div className="roster-row">
      <small>个人码请单独发送，不要发到班级群。</small>
      <button data-download formAction={qrURL} disabled={disabled} aria-label="下载学生二维码 ZIP">个人码 ZIP</button>
      <button data-download name="format" value="csv" disabled={disabled}>导出名单{!disabled && `（${count} 人）`}</button>
      <button type="button" disabled={disabled && !sheet} aria-expanded={Boolean(sheet)} onClick={() => setSheet(sheet ? null : { students: rows ?? individualRows(), version })}>
        {sheet ? '收起打印预览' : '打印个人码'}
      </button>
      {sheet && (disabled || sheet.version !== version ? <p role="status">名单有变，请核对后重新打开打印预览。</p> :
        <PrintSheet students={sheet.students} collaborative={Boolean(rows)} checkURL={checkURL} version={sheet.version} />)}
    </div>
  </details>;
}
