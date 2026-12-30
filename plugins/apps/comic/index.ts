type ComicProgress = {
  page: number;
  mode: 'single' | 'scroll';
  updated: number;
};

type ProgressMap = Record<string, ComicProgress>;

const MAX_BOOKS = 120;
const SCROLL_BATCH = 6;

function isEn(ctx: Files.Context): boolean {
  return (ctx.locale || '').toLowerCase().startsWith('en');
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

function formatSize(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB';
  return (bytes / (1024 * 1024)).toFixed(1) + ' MB';
}

function supportsComic(ctx: Files.Context): boolean {
  if (!ctx.target || ctx.target.directory) return false;
  if (!/\.(cbz|cbr|cbt)$/i.test(ctx.target.name)) return false;
  const caps = ctx.location?.capabilities || [];
  return caps.includes('localFD');
}

export function match(ctx: Files.Context): boolean {
  return supportsComic(ctx);
}

export function onThumbnail(ctx: Files.Context): Files.Result | null {
  if (!supportsComic(ctx)) return null;
  const cover = ctx.files.comic(0, 'page', 0, 384);
  if (!cover?.dataUrl) return null;
  return { thumbnail: cover.dataUrl };
}

function comicPreferences(value?: Partial<Files.ComicPreferences> | null): Files.ComicPreferences {
  return {
    mode: value?.mode === 'single' || value?.mode === 'spread' ? value.mode : 'scroll',
    direction: value?.direction === 'rtl' ? 'rtl' : 'ltr',
    fit: value?.fit === 'width' || value?.fit === 'height' ? value.fit : 'page',
  };
}

export function onOpen(ctx: Files.Context): Files.Result {
  const en = isEn(ctx);
  const item = ctx.items[0];
  const info = ctx.files.comic(0, 'info');
  if (!info || info.total <= 0) {
    return ctx.ui.detail({
      title: item.name,
      body: en ? 'No readable image pages found in this comic archive.' : '未在该漫画包中找到可阅读的图片页面。',
    });
  }

  const key = bookKey(item);
  const map = ctx.store.get<ProgressMap>('progress') || {};
  const saved = map[key];
  let page = saved && Number.isInteger(saved.page) ? saved.page : 0;
  let mode: 'single' | 'scroll' = saved?.mode === 'scroll' ? 'scroll' : 'single';

  const cmd = (ctx.input || '').trim();
  if (cmd.startsWith('{')) {
    const update = JSON.parse(cmd) as { page: number; preferences?: Partial<Files.ComicPreferences> };
    if (update.preferences) {
      const before = comicPreferences(ctx.store.get<Files.ComicPreferences>('preferences'));
      ctx.store.set('preferences', comicPreferences({ ...before, ...update.preferences }));
    }
    if (Number.isInteger(update.page)) {
      const position = Math.min(info.total - 1, Math.max(0, update.page));
      map[key] = { page: position, mode, updated: Date.now() };
      ctx.store.set('progress', prune(map));
    }
    return {};
  }
  if (cmd === 'reader' || cmd.startsWith('image:')) {
    const requested = cmd === 'reader' ? page : Number(cmd.slice(6));
    const current = Number.isInteger(requested) ? Math.max(0, Math.min(info.total - 1, requested)) : 0;
    const rendered = ctx.files.comic(0, 'page', current, 1800);
    return ctx.ui.media({
      title: item.name,
      kind: 'comic',
      current,
      total: info.total,
      src: rendered.dataUrl,
      comicPreferences: cmd === 'reader'
        ? comicPreferences(ctx.store.get<Files.ComicPreferences>('preferences'))
        : undefined,
    });
  }

  if (cmd === 'toc') {
    const items: Files.ListItem[] = info.pages.map((p) => ({
      id: String(p.index),
      title: (en ? 'Page ' : '第 ') + (p.index + 1) + (en ? '' : ' 页') + ' · ' + p.name,
      subtitle: formatSize(p.size),
      icon: 'image',
      tags: p.index === page ? [{ text: en ? 'Current' : '当前页', tone: 'accent' }] : undefined,
      action: { label: en ? 'Open Page' : '跳转到此页', value: 'p:' + p.index, primary: true },
    }));
    return ctx.ui.list({
      title: item.name + (en ? ' · Pages' : ' · 页码目录'),
      searchPlaceholder: en ? 'Filter page filename...' : '搜索页码或图片文件名…',
      items,
      actions: [
        {
          label: en ? 'Back to Reader' : '返回阅读',
          value: 'p:' + page,
          primary: true,
        },
      ],
    });
  }

  if (cmd.startsWith('p:')) {
    const parsed = Number(cmd.slice(2));
    if (Number.isInteger(parsed)) page = parsed;
  } else if (cmd === 'mode:scroll') {
    mode = 'scroll';
  } else if (cmd === 'mode:single') {
    mode = 'single';
  } else if (cmd !== '') {
    const parsed = Number(cmd);
    if (Number.isInteger(parsed)) page = parsed;
  }

  page = Math.max(0, Math.min(info.total - 1, page));

  if (!saved || saved.page !== page || saved.mode !== mode) {
    map[key] = { page, mode, updated: Date.now() };
    try {
      ctx.store.set('progress', prune(map));
    } catch {
      // Never block reading when store quota is full.
    }
  }

  const pct = Math.round(((page + 1) / info.total) * 1000) / 10;
  const actions: Files.ActionItem[] = [];

  if (mode === 'scroll') {
    const end = Math.min(info.total, page + SCROLL_BATCH);
    const slides: Files.MediaSlide[] = [];
    for (let i = page; i < end; i++) {
      const img = ctx.files.comic(0, 'page', i, 1400);
      slides.push({
        title: (en ? 'Page ' : '第 ') + (i + 1) + ' / ' + info.total + (en ? '' : ' 页'),
        subtitle: img.name,
        dataUrl: img.dataUrl,
        width: img.width,
        height: img.height,
      });
    }
    if (page > 0) {
      actions.push({
        label: en ? 'Prev Section' : '上一页',
        value: 'p:' + Math.max(0, page - SCROLL_BATCH),
      });
    }
    if (end < info.total) {
      actions.push({
        label: en ? 'Next Section' : '下一页',
        value: 'p:' + end,
        primary: true,
      });
    }
    actions.push({
      label: en ? 'Single Page Mode' : '单页模式',
      value: 'mode:single',
    });
    actions.push({
      label: en ? 'Page List' : '页码目录',
      value: 'toc',
    });

    return ctx.ui.media({
      title: item.name,
      subtitle:
        (en ? 'Pages ' : '第 ') +
        (page + 1) +
        '–' +
        end +
        ' / ' +
        info.total +
        (en ? ' · Webtoon' : ' 页 · 条漫模式'),
      kind: 'comic',
      mode: 'scroll',
      current: page,
      total: info.total,
      slides,
      metadata: [
        { label: en ? 'Format' : '格式', value: info.format },
        {
          label: en ? 'Progress' : '阅读进度',
          progress: pct,
          value: page + 1 + ' / ' + info.total + ' (' + pct.toFixed(0) + '%)',
        },
      ],
      actions,
    });
  }

  const rendered = ctx.files.comic(0, 'page', page, 1800);
  if (page > 0) {
    actions.push({
      label: en ? 'Prev Page' : '上一页',
      value: 'p:' + (page - 1),
    });
  }
  if (page + 1 < info.total) {
    actions.push({
      label: en ? 'Next Page' : '下一页',
      value: 'p:' + (page + 1),
      primary: true,
    });
  }
  actions.push({
    label: en ? 'Webtoon Scroll' : '条漫模式',
    value: 'mode:scroll',
  });
  actions.push({
    label: en ? 'Page List' : '页码目录',
    value: 'toc',
  });

  const metadata: Files.MetaField[] = [
    { label: en ? 'Format' : '格式', value: info.format },
    {
      label: en ? 'Progress' : '阅读进度',
      progress: pct,
      value: page + 1 + ' / ' + info.total + ' (' + pct.toFixed(0) + '%)',
    },
  ];
  if (rendered.width && rendered.height) {
    metadata.push({
      label: en ? 'Dimensions' : '尺寸',
      value: rendered.width + ' × ' + rendered.height,
    });
  }

  return ctx.ui.media({
    title: item.name,
    subtitle: rendered.name || undefined,
    kind: 'comic',
    mode: 'single',
    current: page,
    total: info.total,
    src: rendered.dataUrl,
    metadata,
    actions,
  });
}

export function onBeforeClose(): Files.Result {
  return { preventClose: false };
}

export function onClose(ctx: Files.Context): void {
  try {
    ctx.store.set('lastClosed', Date.now());
  } catch {
    // Ignore close bookkeeping failures.
  }
}
