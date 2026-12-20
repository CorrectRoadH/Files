type ClipEntry = {
  id: string;
  text: string;
  kind: string;
  directory: boolean;
};

const MAX_ITEMS = 30;

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

function makeId(text: string): string {
  let h1 = 2166136261;
  let h2 = 0x811c9dc5;
  for (let i = 0; i < text.length; i++) {
    const c = text.charCodeAt(i);
    h1 = Math.imul(h1 ^ c, 16777619) >>> 0;
    h2 = Math.imul(h2 ^ (c + i), 2246822519) >>> 0;
  }
  return 'c' + h1.toString(16).padStart(8, '0') + h2.toString(16).padStart(8, '0');
}

function loadHistory(ctx: Files.Context): ClipEntry[] {
  const saved = ctx.store.get<ClipEntry[]>('history');
  return Array.isArray(saved) ? saved : [];
}

function saveHistory(ctx: Files.Context, entries: ClipEntry[]) {
  const trimmed = entries.slice(0, MAX_ITEMS).map(e => ({
    id: e.id,
    text: clip(e.text, 300),
    kind: clip(e.kind, 32),
    directory: Boolean(e.directory),
  }));
  try {
    ctx.store.set('history', trimmed);
  } catch {
    // Ignore quota failures so copying still succeeds.
  }
}

function renderList(
  ctx: Files.Context,
  entries: ClipEntry[],
  title: string,
  joined: string,
  toast?: Files.ToastSpec,
): Files.Result {
  const items: Files.ListItem[] = entries.map(entry => ({
    id: clip(entry.id, 128),
    title: clip(entry.text, 256),
    subtitle: entry.kind,
    icon: entry.directory ? 'folder' : 'file',
    tags: [{ text: entry.kind, tone: 'accent' }],
    action: { label: '复制', copy: entry.text, primary: true },
    actions: [
      { label: '复制', copy: entry.text, primary: true },
      { label: '移除', value: 'remove:' + entry.id, danger: true },
    ],
  }));

  const actions: Files.ActionItem[] = [];
  if (joined && joined.length <= 65536) {
    actions.push({ label: '复制全部本次结果', copy: joined, primary: true });
  }
  if (entries.length > 0) {
    actions.push({
      label: '清空记录',
      value: 'clear',
      danger: true,
      confirm: '确定清空全部剪贴板记录吗？',
    });
  }

  return ctx.ui.list({
    title,
    searchPlaceholder: '搜索名称或路径…',
    empty: {
      title: '剪贴板列表为空',
      description: '在文件或目录菜单中选择「复制名称」「复制路径」或「复制当前路径」即可添加记录。',
    },
    items,
    actions: actions.length ? actions : undefined,
    toast,
  });
}

export function run(ctx: Files.Context): Files.Result {
  const rawInput = (ctx.input || '').trim();
  const history = loadHistory(ctx);

  if (rawInput === 'clear') {
    saveHistory(ctx, []);
    return renderList(ctx, [], '剪贴板记录（0 项）', '', {
      title: '已清空剪贴板记录',
      tone: 'info',
    });
  }

  if (rawInput.startsWith('remove:')) {
    const id = rawInput.slice('remove:'.length);
    const next = history.filter(e => e.id !== id);
    saveHistory(ctx, next);
    return renderList(ctx, next, '剪贴板记录（' + next.length + ' 项）', '', {
      title: '已移除记录',
      tone: 'info',
    });
  }

  if (ctx.action === 'history') {
    return renderList(ctx, history, '剪贴板记录（' + history.length + ' 项）', '');
  }

  const added: ClipEntry[] = [];
  if (ctx.action === 'folder' || ctx.items.length === 0) {
    const folderPath = '/' + ctx.directory.join('/');
    added.push({
      id: makeId('folder:' + folderPath),
      text: folderPath,
      kind: '当前路径',
      directory: true,
    });
  } else {
    for (const item of ctx.items) {
      const isName = ctx.action === 'name';
      const text = isName ? item.name : '/' + item.path.join('/');
      if (!text) continue;
      added.push({
        id: makeId((isName ? 'name:' : 'path:') + text),
        text,
        kind: isName ? '名称' : '路径',
        directory: item.directory,
      });
    }
  }

  if (added.length === 0) {
    return ctx.ui.toast('没有可复制的项目', 'warning');
  }

  const seen: Record<string, boolean> = {};
  const merged: ClipEntry[] = [];
  for (const entry of [...added, ...history]) {
    if (seen[entry.id]) continue;
    seen[entry.id] = true;
    merged.push(entry);
    if (merged.length >= MAX_ITEMS) break;
  }
  saveHistory(ctx, merged);

  const joined = added.map(e => e.text).join('\n');
  const label =
    ctx.action === 'name'
      ? '复制名称'
      : ctx.action === 'path'
        ? '复制路径'
        : '复制当前路径';

  return renderList(ctx, merged, '剪贴板 · ' + label + '（' + merged.length + ' 项）', joined, {
    title: '已准备 ' + added.length + ' 项，点击按钮即可复制',
    tone: 'success',
  });
}
