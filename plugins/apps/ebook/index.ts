type Position = Files.EbookPosition;
type Preferences = Files.EbookPreferences;
type Bookmark = Position & { updated: number };
type ProgressMap = Record<string, Bookmark>;

const MAX_BOOKS = 120;
// The store limits each JSON value to 16 KiB.
const MAX_PROGRESS_BYTES = 16000;

function bookKey(ctx: Files.Context, item: Files.Item): string {
  return JSON.stringify([ctx.location?.provider || 'local', ctx.location?.id || 'local',
    item.path || [item.name], item.size]);
}

function trimProgress(map: ProgressMap): ProgressMap {
  const next: ProgressMap = {};
  let budget = MAX_PROGRESS_BYTES;
  const keys = Object.keys(map).sort((a, b) => map[b].updated - map[a].updated);
  for (const key of keys.slice(0, MAX_BOOKS)) {
    const entry = map[key];
    const json = JSON.stringify(key) + JSON.stringify(entry);
    budget -= json.replace(/[^\x00-\x7f]/g, 'xxx').length + 2;
    if (budget < 0) break;
    next[key] = entry;
  }
  return next;
}

function validPosition(p: Position): boolean {
  return !!p && Number.isSafeInteger(p.chapter) && p.chapter >= 0 &&
    Number.isFinite(p.fraction) && p.fraction >= 0 && p.fraction <= 1;
}

function validPreferences(p: Preferences): boolean {
  return !!p && ['paginated', 'scrolled'].includes(p.flow) &&
    ['system', 'light', 'sepia', 'dark'].includes(p.theme) &&
    ['serif', 'sans-serif', 'monospace'].includes(p.font) &&
    Number.isInteger(p.fontSize) && p.fontSize >= 12 && p.fontSize <= 36 &&
    Number.isFinite(p.lineHeight) && p.lineHeight >= 1.2 && p.lineHeight <= 2.4 &&
    Number.isInteger(p.lineWidth) && p.lineWidth >= 320 && p.lineWidth <= 900;
}

export function match(ctx: Files.Context) {
  return !!ctx.target && !ctx.target.directory && /\.(epub|mobi|azw3|kf8|fb2)$/i.test(ctx.target.name);
}

export function onOpen(ctx: Files.Context): Files.Result {
  const item = ctx.items[0];
  const key = bookKey(ctx, item);
  if (ctx.input) {
    const update = JSON.parse(ctx.input) as Files.EbookSpec;
    if (update.preferences && validPreferences(update.preferences)) {
      const { flow, theme, font, fontSize, lineHeight, lineWidth } = update.preferences;
      ctx.store.set('preferences', { flow, theme, font, fontSize, lineHeight, lineWidth });
    }
    const p = update.position;
    if (p && validPosition(p)) {
      const bookmark: Bookmark = { chapter: p.chapter, fraction: p.fraction, updated: Date.now() };
      if (typeof p.cfi === 'string' && p.cfi.length <= 512 && p.cfi.startsWith('epubcfi(') && p.cfi.endsWith(')')) {
        bookmark.cfi = p.cfi;
      }
      for (let attempt = 0; attempt < 4; attempt++) {
        const old = ctx.store.get<ProgressMap>('positions');
        const next = trimProgress({ ...old, [key]: bookmark });
        if (ctx.store.compareAndSet('positions', old, next)) return {};
      }
      throw new Error('无法保存阅读进度');
    }
    return {};
  }

  let position: Position | undefined = ctx.store.get<ProgressMap>('positions')?.[key];
  if (!position && (!ctx.location?.provider || ctx.location.locality === 'local')) {
    const old = ctx.store.get<ProgressMap>('progress')?.[item.name + ':' + item.size];
    const chapter = old?.chapter ?? (item.version ? ctx.store.get<number>(item.version) : null);
    if (typeof chapter === 'number' && Number.isSafeInteger(chapter) && chapter >= 0) {
      position = { chapter, fraction: 0 };
    }
  }
  const preferences = ctx.store.get<Preferences>('preferences');
  return {
    view: {
      kind: 'ebook',
      ebook: { position, preferences: preferences && validPreferences(preferences) ? preferences : undefined },
    },
  };
}

// The host generates and caches ebook thumbnails before consulting plugins.
export function onThumbnail() {
  return null;
}
