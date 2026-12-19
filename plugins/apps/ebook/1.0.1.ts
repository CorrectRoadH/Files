type ProgressMap = Record<string, { chapter: number; updated: number }>;

const MAX_BOOKS = 120;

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
  return !!ctx.target && /\.epub$/i.test(ctx.target.name);
}

export function onOpen(ctx: Files.Context) {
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
  const chapter = ctx.input === '' ? current : Number(ctx.input);
  const result = ctx.files.ebook(0, chapter);
  if (chapter !== saved) {
    map[key] = { chapter, updated: Date.now() };
    try {
      ctx.store.set('progress', prune(map));
    } catch {
      // Never block reading if store quota is tight.
    }
  }
  return result;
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
