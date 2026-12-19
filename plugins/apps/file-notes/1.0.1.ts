type NoteRecord = {
  path: string;
  note: string;
  tags: string[];
  updated: string;
};

const TRASH_PREFIX = '[已移入回收站] ';

function pathKey(parts: string[]): string {
  return parts.join('/');
}

function docKey(path: string): string {
  // Deterministic safe key derived from path without '/' or special chars.
  let h1 = 2166136261;
  let h2 = 0x811c9dc5;
  for (let i = 0; i < path.length; i++) {
    const c = path.charCodeAt(i);
    h1 = Math.imul(h1 ^ c, 16777619) >>> 0;
    h2 = Math.imul(h2 ^ (c + i), 2246822519) >>> 0;
  }
  return 'n-' + h1.toString(16).padStart(8, '0') + h2.toString(16).padStart(8, '0');
}

function extractTags(text: string): string[] {
  const matches = text.match(/#[^\s#,，。；;]+/g) || [];
  const seen: Record<string, boolean> = {};
  const tags: string[] = [];
  for (const tag of matches) {
    if (!seen[tag]) {
      seen[tag] = true;
      tags.push(tag);
    }
  }
  return tags;
}

function loadAllNoteEntries(ctx: Files.Context): { key: string; value: NoteRecord }[] {
  const all: { key: string; value: NoteRecord }[] = [];
  for (let offset = 0; offset < 1000; offset += 100) {
    const batch = ctx.collections.list<NoteRecord>('notes', { limit: 100, offset });
    for (const d of batch) all.push(d);
    if (batch.length < 100) break;
  }
  return all;
}

function loadAllNotes(ctx: Files.Context): NoteRecord[] {
  return loadAllNoteEntries(ctx).map(d => d.value);
}

export function settings(ctx: Files.Context) {
  const limit = Number(ctx.profile.limit || 50);
  if (!Number.isInteger(limit) || limit < 1 || limit > 200) {
    throw Error('显示条数需在 1 到 200 之间');
  }
}

export function onEvent(ctx: Files.Context) {
  const ev = ctx.event;
  if (!ev || !ev.path || ev.path.length === 0) return;
  const oldPath = pathKey(ev.path);
  const oldPrefix = oldPath + '/';
  const now = new Date().toISOString();

  if (ev.type === 'moved' && ev.destination && ev.destination.length > 0) {
    const nextBase = pathKey(ev.destination);
    for (const entry of loadAllNoteEntries(ctx)) {
      const rec = entry.value;
      if (rec.path !== oldPath && !rec.path.startsWith(oldPrefix)) continue;
      const nextPath = rec.path === oldPath ? nextBase : nextBase + rec.path.slice(oldPath.length);
      const nextKey = docKey(nextPath);
      ctx.collections.set('notes', nextKey, {
        path: nextPath,
        note: rec.note,
        tags: rec.tags,
        updated: now,
      });
      if (nextKey !== entry.key) ctx.collections.delete('notes', entry.key);
    }
  } else if (ev.type === 'trashed') {
    for (const entry of loadAllNoteEntries(ctx)) {
      const rec = entry.value;
      if (rec.path !== oldPath && !rec.path.startsWith(oldPrefix)) continue;
      if (rec.note.startsWith(TRASH_PREFIX)) continue;
      ctx.collections.set('notes', entry.key, {
        path: rec.path,
        note: TRASH_PREFIX + rec.note,
        tags: rec.tags,
        updated: now,
      });
    }
  } else if (ev.type === 'restored') {
    for (const entry of loadAllNoteEntries(ctx)) {
      const rec = entry.value;
      if (rec.path !== oldPath && !rec.path.startsWith(oldPrefix)) continue;
      if (!rec.note.startsWith(TRASH_PREFIX)) continue;
      ctx.collections.set('notes', entry.key, {
        path: rec.path,
        note: rec.note.slice(TRASH_PREFIX.length),
        tags: rec.tags,
        updated: now,
      });
    }
  }
}

export function page(ctx: Files.Context) {
  const limit = Math.max(1, Math.min(200, Number(ctx.profile.limit || 50)));
  const list = loadAllNotes(ctx)
    .sort((a, b) => (b.updated > a.updated ? 1 : b.updated < a.updated ? -1 : 0))
    .slice(0, limit);
  if (list.length === 0) {
    return ctx.ui.message('还没有文件备注。右键任意文件或文件夹选择「编辑备注 / 标签」即可开始记录。', '文件备注');
  }
  return ctx.ui.table(
    ['路径', '标签', '备注', '更新时间 (UTC)'],
    list.map(item => [item.path, item.tags.join(' ') || '—', item.note, item.updated.slice(0, 19).replace('T', ' ')]),
    '全部文件备注（' + list.length + ' 条）',
  );
}

export function run(ctx: Files.Context) {
  if (ctx.action === 'filter') {
    if (!ctx.input.trim()) {
      return ctx.ui.prompt('输入要筛选的关键词或 #标签：');
    }
    const q = ctx.input.trim().toLowerCase();
    const rows = loadAllNotes(ctx)
      .filter(item =>
        item.path.toLowerCase().includes(q) ||
        item.note.toLowerCase().includes(q) ||
        item.tags.some(t => t.toLowerCase().includes(q)),
      )
      .map(item => [item.path, item.tags.join(' ') || '—', item.note]);
    if (rows.length === 0) {
      return ctx.ui.message('没有找到包含「' + ctx.input.trim() + '」的文件备注。', '备注筛选');
    }
    return ctx.ui.table(['路径', '标签', '备注'], rows, '筛选结果 · ' + ctx.input.trim());
  }

  if (ctx.items.length === 0) return page(ctx);
  const targetPath = pathKey(ctx.items[0].path);
  const key = docKey(targetPath);
  const current = ctx.collections.get<NoteRecord>('notes', key);

  if (ctx.action === 'view') {
    if (!current) {
      return ctx.ui.message('「' + targetPath + '」暂无备注。', '文件备注');
    }
    const lines = [
      '路径：' + current.path,
      '标签：' + (current.tags.join(' ') || '无'),
      '更新：' + current.updated.slice(0, 19).replace('T', ' ') + ' UTC',
      '',
      current.note,
    ];
    return ctx.ui.message(lines.join('\n'), ctx.items[0].name + ' · 备注');
  }

  if (ctx.action === 'edit') {
    if (ctx.input === '') {
      const hint = current
        ? '当前备注：' + current.note + '\n输入新备注（支持 #标签，输入 - 删除备注）：'
        : '为「' + ctx.items[0].name + '」输入备注（支持 #标签，例如：报销凭证 #财务 #2026）：';
      return ctx.ui.prompt(hint);
    }
    const text = ctx.input.trim();
    if (text === '-' || text === '') {
      ctx.collections.delete('notes', key);
      return ctx.ui.message('已清除「' + targetPath + '」的备注。', '文件备注');
    }
    const tags = extractTags(text);
    ctx.collections.set('notes', key, {
      path: targetPath,
      note: text,
      tags,
      updated: new Date().toISOString(),
    });
    return ctx.ui.message('已保存备注' + (tags.length ? '（标签：' + tags.join(' ') + '）' : '') + '。', '文件备注');
  }

  return page(ctx);
}
