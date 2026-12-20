type ProgressMap = Record<string, { chapter: number; updated: number }>;

const MAX_BOOKS = 120;
const MAX_BODY_CHARS = 64000;

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

function bookKey(item: Files.Item): string {
  return item.name + ':' + item.size;
}

function prune(map: ProgressMap): ProgressMap {
  const keys = Object.keys(map);
  if (keys.length <= MAX_BOOKS) return map;
  keys.sort((a, b) => (map[b]?.updated || 0) - (map[a]?.updated || 0));
  const next: ProgressMap = {};
  for (let i = 0; i < MAX_BOOKS; i++) {
    next[keys[i]] = map[keys[i]];
  }
  return next;
}

export function match(ctx: Files.Context) {
  if (!ctx.target || ctx.target.directory || !/\.epub$/i.test(ctx.target.name)) return false;
  const caps = ctx.location?.capabilities || [];
  return caps.includes('localFD');
}

export function onOpen(ctx: Files.Context): Files.Result {
  const item = ctx.items[0];
  const key = bookKey(item);
  const map = ctx.store.get<ProgressMap>('progress') || {};
  let saved = map[key]?.chapter;
  if (saved === undefined && item.version) {
    const legacy = ctx.store.get<number>(item.version);
    if (typeof legacy === 'number') {
      saved = legacy;
    }
  }
  const current = saved || 0;
  const parsed = ctx.input === '' ? current : Number(ctx.input);
  const chapter = Number.isInteger(parsed) && parsed >= 0 ? parsed : current;
  const raw = ctx.files.ebook(0, chapter);

  if (chapter !== saved) {
    map[key] = { chapter, updated: Date.now() };
    try {
      ctx.store.set('progress', prune(map));
    } catch {
      // Never block reading if store quota is tight.
    }
  }

  const title = clip(raw.title || item.name, 256);
  const progressMatch = /·\s*(\d+)\s*\/\s*(\d+)\s*$/.exec(title);
  const metadata: Files.MetaField[] = [{ label: '书籍', value: item.name }];

  if (progressMatch) {
    const cur = Number(progressMatch[1]);
    const total = Number(progressMatch[2]);
    const pct = total > 0 ? Math.max(0, Math.min(100, Math.round((cur / total) * 1000) / 10)) : 0;
    metadata.push({
      label: '阅读进度',
      progress: pct,
      value: '第 ' + cur + ' / ' + total + ' 章（' + pct.toFixed(0) + '%）',
    });
  } else {
    metadata.push({ label: '当前章节', value: '第 ' + (chapter + 1) + ' 章' });
  }

  const text = raw.text || '';
  const body = text
    ? text.length > MAX_BODY_CHARS
      ? text.slice(0, MAX_BODY_CHARS) + '\n…（本章过长，已截断显示）'
      : text
    : '（本章节暂无正文内容）';

  const actions: Files.ActionItem[] = (raw.choices || []).map(choice => ({
    label: choice.label,
    value: choice.value,
    primary: choice.label === '下一章',
  }));

  return ctx.ui.detail({
    title,
    subtitle: item.path && item.path.length ? clip('/' + item.path.join('/'), 256) : undefined,
    body,
    metadata,
    actions: actions.length ? actions : undefined,
  });
}

export function onBeforeClose() {
  return { preventClose: false };
}

export function onClose(ctx: Files.Context) {
  try {
    ctx.store.set('lastClosed', Date.now());
  } catch {
    // Ignore close bookkeeping failures.
  }
}
