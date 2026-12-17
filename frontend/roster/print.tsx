import { useRef, useState } from 'react';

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

function PrintSheet({ students, collaborative }: { students: readonly Pupil[]; collaborative: boolean }) {
  const [loaded, setLoaded] = useState(0);
  const [failed, setFailed] = useState(false);
  const [title] = useState(() => document.querySelector<HTMLElement>('.roster')!.dataset.period!);
  const received = useRef(0);
  const ready = loaded === students.length;
  const batchEnd = Math.min(loaded + 8, students.length);
  const path = collaborative ? '/admin/collaborative/qr/' : '/admin/qr/';
  return <section className="roster-print" aria-label="个人码打印预览" data-ready={ready}>
    <div className="roster-row">
      <strong>{title}，共 {students.length} 人</strong>
      <button type="button" className="roster-primary" disabled={!ready} onClick={() => window.print()}>打印这 {students.length} 人的二维码</button>
    </div>
    {failed ? <p role="alert" className="roster-error">二维码未能全部加载。请刷新名单，核对学生后重新打开打印预览。</p> :
      <p role="status">{ready ? '请按姓名单独分发，个人码不要发到班级群。' : `正在加载二维码，已收到 ${loaded} 张。`}</p>}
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

export function RosterDownloads({ disabled, rows, qrURL, count }: {
  disabled: boolean; rows?: readonly Pupil[]; qrURL: string; count: number;
}) {
  const [sheet, setSheet] = useState<readonly Pupil[] | null>(null);
  // A progress-only event can leave the printout open. A name change or a
  // reset access code must never leave the old sheet available for printing.
  const stale = sheet && rows && (sheet.length !== rows.length || rows.some((row, i) =>
    row.href !== sheet[i].href || row.name !== sheet[i].name || row.code !== sheet[i].code || row.className !== sheet[i].className));
  return <details className="downloads" onToggle={event => { if (!event.currentTarget.open) setSheet(null); }}>
    <summary>导出与打印</summary>
    <div className="roster-row">
      <small>个人码请单独发送，不要发到班级群。</small>
      <button data-download formAction={qrURL} disabled={disabled} aria-label="下载学生二维码 ZIP">个人码 ZIP</button>
      <button data-download name="format" value="csv" disabled={disabled}>导出名单{!disabled && `（${count} 人）`}</button>
      <button type="button" disabled={disabled && !sheet} aria-expanded={Boolean(sheet)} onClick={() => setSheet(sheet ? null : rows ?? individualRows())}>
        {sheet ? '收起打印预览' : '打印个人码'}
      </button>
      {sheet && (disabled || stale ? <p role="status">名单有变，请核对后重新打开打印预览。</p> :
        <PrintSheet students={sheet} collaborative={Boolean(rows)} />)}
    </div>
  </details>;
}
