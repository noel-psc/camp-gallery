import { useLayoutEffect, useRef, useState } from 'react';
import { copyPrompt, prompts } from './personal-prompts';

const steps = [
  ['画古风人物', '用一张人像照片，画出故事里的主角。'],
  ['润色我的穿越故事', '把自己写的故事交给 AI，补充动作和对话。'],
  ['把故事分成画面', '按故事的先后顺序，列出 6～8 个画面。'],
  ['画一套连环画', '给 AI 看主角的画像和画面清单，再选一种画风。'],
  ['让插图动起来', '选一张插图，做成 5～8 秒的有声视频。'],
];

type CopyState = { index: number; manual: string; copied: boolean };

export function Stories() {
  const [result, setResult] = useState<CopyState | null>(null);
  const [busy, setBusy] = useState(false);
  const source = useRef<HTMLButtonElement>(null);
  const manual = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    if (busy) return;
    if (result?.manual) {
      manual.current!.focus();
      manual.current!.select();
      manual.current!.setSelectionRange(0, result.manual.length);
    } else {
      source.current?.focus({ preventScroll: true });
    }
  }, [busy, result]);

  async function copy(index: number, button: HTMLButtonElement) {
    source.current = button;
    setResult(null);
    setBusy(true);
    const feedback = await copyPrompt(prompts[index], window.isSecureContext ? navigator.clipboard : undefined, document);
    setResult({ ...feedback, index });
    setBusy(false);
  }

  return <>
    <ol className="personal-steps">
      {steps.map(([title, hint], index) => <li key={title}>
        <div><h3>{title}</h3><p>{hint}</p></div>
        <button type="button" className="button button-soft" data-copy-prompt={index} disabled={busy}
          aria-label={`复制提示词：${title}`} onClick={event => void copy(index, event.currentTarget)}>
          {result?.copied && result.index === index ? '已复制' : '复制提示词'}
        </button>
      </li>)}
    </ol>
    <p id="prompt-status" role="status">{result && (result.copied
      ? `已复制「${steps[result.index][0]}」的提示词。到 AI 工具里粘贴，按自己的想法改写【】里的内容。`
      : '自动复制未成功。请长按下方文字，先点“全选”，再点“复制”。')}</p>
    <div id="prompt-manual" hidden={!result?.manual}>
      <label htmlFor="prompt-manual-text">手动复制提示词</label>
      <textarea ref={manual} id="prompt-manual-text" rows={6} readOnly value={result?.manual || ''} />
      <button type="button" className="text-button" id="prompt-manual-close" onClick={() => setResult(null)}>收起提示词</button>
    </div>
  </>;
}
