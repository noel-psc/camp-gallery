const assert = require('node:assert/strict');
const { before, test } = require('node:test');

let prompts, copyPrompt;
before(async () => {
  ({ prompts, copyPrompt } = await import('../../frontend/personal-prompts.ts'));
});

function clipboardPage(allowed = true) {
  let input;
  const copied = [];
  const page = {
    body: { append(element) { input = element; } },
    createElement() {
      return {
        focus() {}, select() {},
        setSelectionRange(start, end) { this.range = [start, end]; },
        remove() { input = null; },
      };
    },
    execCommand(command) {
      if (allowed === 'unsupported') throw new Error('unsupported');
      if (command !== 'copy' || !allowed) return false;
      copied.push(input.value.slice(...input.range));
      return true;
    },
  };
  return { copied, page, current: () => input };
}

test('HTTP copies each complete course prompt synchronously while the click is still active', async () => {
  const ui = clipboardPage();
  const starts = ['请参考我上传的人像照片', '请帮我润色我上传的故事', '请把我刚才润色好的故事', '请参考我上传的古风人物画像', '请把我上传的这张连环画插图'];
  for (const [index, start] of starts.entries()) {
    const pending = copyPrompt(prompts[index], undefined, ui.page);
    const value = ui.copied[index];
    assert.ok(value.startsWith(start));
    assert.match(value, /要求：/);
    assert.match(value, /不要生成水印/);
    assert.match(value, /请去除水印后再输出最终/);
    assert.deepEqual(await pending, { copied: true, manual: '' });
    assert.equal(ui.current(), null);
  }
  assert.match(ui.copied[0], /我穿越到古代啦/);
  assert.match(ui.copied[1], /　　这是故事的第一自然段。/);
  assert.match(ui.copied[2], /6～8个连续画面/);
  for (const style of ['画风A：黑白水墨画', '画风B：工笔重彩', '画风C：传统年画', '画风D：国风儿童插画']) {
    assert.ok(ui.copied[3].includes(style));
  }
  assert.match(ui.copied[4], /有声短视频/);
  assert.match(ui.copied[4], /背景音乐、环境音和动作音效/);
  assert.match(ui.copied[4], /无需人物对白或旁白/);
  assert.match(ui.copied[4], /请直接生成带有音频的视频/);
});

test('a secure clipboard is tried first and permission denial falls back to the selected text', async () => {
  const ui = clipboardPage();
  const written = [];
  const clipboard = { async writeText(text) { written.push(text); } };
  const denied = { async writeText() { throw new Error('permission denied'); } };
  assert.equal((await copyPrompt(prompts[2], clipboard, ui.page)).copied, true);
  assert.deepEqual(written, [prompts[2]]);
  assert.deepEqual(ui.copied, []);
  assert.equal((await copyPrompt(prompts[3], denied, ui.page)).copied, true);
  assert.deepEqual(ui.copied, [prompts[3]]);
  assert.equal(ui.current(), null);
});

test('blocked clipboard never claims success and returns the chosen prompt for manual copy', async () => {
  for (const allowed of [false, 'unsupported']) {
    const ui = clipboardPage(allowed);
    const result = await copyPrompt(prompts[4], undefined, ui.page);
    assert.equal(result.copied, false);
    assert.match(result.manual, /让故事动起来啦/);
    assert.equal(ui.current(), null);
    assert.deepEqual(ui.copied, []);
  }
});
