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

function parentDirOf(p: string): string[] {
  const parts = p.split('/').filter(Boolean);
  return parts.length > 1 ? parts.slice(0, -1) : [];
}

function docKey(path: string): string {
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
  for (let offset = 0; offset < 1024; offset += 100) {
    const batch = ctx.collections.list<NoteRecord>('notes', { limit: 100, offset });
    for (const d of batch) all.push(d);
    if (batch.length < 100) break;
  }
  return all;
}

function loadAllNotes(ctx: Files.Context): NoteRecord[] {
  return loadAllNoteEntries(ctx).map((d) => d.value);
}

function noteDetail(rec: NoteRecord): Files.DetailSpec {
  const name = rec.path.split('/').pop() || rec.path;
  const dir = parentDirOf(rec.path);
  return {
    title: name,
    subtitle: rec.path,
    body: rec.note,
    metadata: [
      { label: '路径', value: '/' + rec.path, copy: true },
      {
        label: '标签',
        tags: rec.tags.length
          ? rec.tags.slice(0, 6).map((t) => ({ text: t, tone: 'accent' as const }))
          : [{ text: '无标签', tone: 'neutral' as const }],
      },
      { label: '更新时间', value: rec.updated.slice(0, 19).replace('T', ' ') + ' UTC' },
    ],
    actions: [
      { label: '打开所在目录', navigate: dir, primary: true },
      { label: '复制备注', copy: rec.note },
    ],
  };
}

export function settings(ctx: Files.Context) {
  const limit = Number(ctx.profile.limit || 50);
  if (!Number.isInteger(limit) || limit < 1 || limit > 200) {
    throw Error('显示条数需在 1 到 200 之间');
  }
}

function fileExtOf(path: string): string {
  const name = path.split('/').pop() || path;
  const dot = name.lastIndexOf('.');
  if (dot <= 0 || dot === name.length - 1) return '';
  return name.slice(dot + 1).toLowerCase();
}

export function onSearch(ctx: Files.Context): Files.Result {
  const raw = (ctx.input || '').trim().toLowerCase();
  if (!raw) return { hits: [] };

  const tokens: string[] = [];
  const exts: Record<string, boolean> = {};
  let hasExtFilter = false;
  for (const field of raw.split(/\s+/)) {
    if (!field) continue;
    if (field.startsWith('ext:') && field.length > 4) {
      for (const part of field.slice(4).split(',')) {
        const clean = part.replace(/^\.+/, '').trim();
        if (clean) {
          exts[clean] = true;
          hasExtFilter = true;
        }
      }
      continue;
    }
    if ((field.startsWith('type:') && field.length > 5) || (field.startsWith('size:') && field.length > 5)) {
      continue;
    }
    tokens.push(field);
  }
  if (tokens.length === 0) return { hits: [] };

  const dirPrefix = ctx.directory && ctx.directory.length > 0 ? pathKey(ctx.directory) : '';
  const dirSubPrefix = dirPrefix ? dirPrefix + '/' : '';

  const notes = loadAllNotes(ctx);
  const hits: Files.SearchHit[] = [];
  for (const rec of notes) {
    if (dirPrefix && rec.path !== dirPrefix && !rec.path.startsWith(dirSubPrefix)) continue;
    if (hasExtFilter && !exts[fileExtOf(rec.path)]) continue;
    const hay = (rec.path + '\n' + rec.note + '\n' + rec.tags.join(' ')).toLowerCase();
    let matched = true;
    for (const tok of tokens) {
      if (!hay.includes(tok)) {
        matched = false;
        break;
      }
    }
    if (!matched) continue;
    const parts = rec.path.split('/').filter(Boolean);
    const name = parts[parts.length - 1] || rec.path;
    hits.push({
      title: name,
      subtitle: '/' + rec.path,
      snippet: rec.note.length > 160 ? rec.note.slice(0, 159) + '…' : rec.note,
      icon: 'tag',
      path: parts,
      directory: false,
    });
    if (hits.length >= 25) break;
  }
  return { hits };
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

function buildList(notes: NoteRecord[], title: string): Files.Result {
  const items: Files.ListItem[] = notes.map((rec) => {
    const name = rec.path.split('/').pop() || rec.path;
    const trashed = rec.note.startsWith(TRASH_PREFIX);
    return {
      id: rec.path,
      title: name,
      subtitle: rec.path,
      icon: trashed ? 'alert' : 'tag',
      tags: rec.tags.slice(0, 3).map((t) => ({
        text: t,
        tone: (trashed ? 'warning' : 'accent') as Files.TagTone,
      })),
      action: { label: '打开目录', navigate: parentDirOf(rec.path) },
      detail: noteDetail(rec),
    };
  });
  return {
    title,
    view: {
      kind: 'list',
      list: {
        title,
        searchPlaceholder: '按文件名、路径、备注或 #标签即时筛选…',
        empty: {
          title: '还没有文件备注',
          description: '右键任意文件或文件夹选择「编辑备注 / 标签」即可开始记录。',
        },
        items,
      },
    },
  };
}

export function page(ctx: Files.Context) {
  const limit = Math.max(1, Math.min(200, Number(ctx.profile.limit || 50)));
  const list = loadAllNotes(ctx)
    .sort((a, b) => (b.updated > a.updated ? 1 : b.updated < a.updated ? -1 : 0))
    .slice(0, limit);
  return buildList(list, '全部文件备注（' + list.length + ' 条）');
}

export function run(ctx: Files.Context) {
  if (ctx.action === 'filter') {
    if (!ctx.input.trim()) {
      return ctx.ui.form({
        title: '按关键词或 #标签筛选备注',
        fields: [
          {
            id: 'query',
            label: '关键词或 #标签',
            type: 'text',
            placeholder: '例如 #财务 或 报销',
            required: true,
          },
        ],
        submitLabel: '筛选',
      });
    }
    let q = ctx.input.trim();
    if (q.startsWith('{')) {
      try {
        const parsed = JSON.parse(q) as { query?: string };
        q = (parsed.query || '').trim();
      } catch {
        // Treat as literal query.
      }
    }
    const lower = q.toLowerCase();
    const matched = loadAllNotes(ctx).filter(
      (item) =>
        item.path.toLowerCase().includes(lower) ||
        item.note.toLowerCase().includes(lower) ||
        item.tags.some((t) => t.toLowerCase().includes(lower)),
    );
    return buildList(matched, '备注筛选 · ' + q + '（' + matched.length + ' 条）');
  }

  if (ctx.items.length === 0) return page(ctx);
  const targetPath = pathKey(ctx.items[0].path);
  const key = docKey(targetPath);
  const current = ctx.collections.get<NoteRecord>('notes', key);

  if (ctx.action === 'view') {
    if (!current) {
      return ctx.ui.detail({
        title: ctx.items[0].name + ' · 备注',
        subtitle: '/' + targetPath,
        body: '此项目暂无备注。',
      });
    }
    return ctx.ui.detail(noteDetail(current));
  }

  if (ctx.action === 'edit') {
    if (ctx.input === '') {
      return ctx.ui.form({
        title: '编辑备注 · ' + ctx.items[0].name,
        description: '/' + targetPath,
        fields: [
          {
            id: 'note',
            label: '备注内容（支持 #标签）',
            type: 'textarea',
            defaultValue: current?.note || '',
            placeholder: '例如：报销凭证 #财务 #2026',
            hint: '使用 #标签 可按分类筛选，并支持在 ⌘K 全局搜索',
          },
          ...(current
            ? [
                {
                  id: 'remove',
                  label: '清除此备注',
                  type: 'checkbox' as const,
                },
              ]
            : []),
        ],
        submitLabel: '保存备注',
      });
    }
    let text = ctx.input.trim();
    let shouldRemove = text === '-' || text === '';
    if (text.startsWith('{')) {
      try {
        const parsed = JSON.parse(text) as { note?: string; remove?: boolean };
        shouldRemove = Boolean(parsed.remove) || !(parsed.note || '').trim();
        text = (parsed.note || '').trim();
      } catch {
        // Keep raw text for backwards compatibility.
      }
    }
    if (shouldRemove) {
      ctx.collections.delete('notes', key);
      return ctx.ui.detail({
        title: '文件备注',
        subtitle: '/' + targetPath,
        body: '已清除该项目的备注。',
        toast: { title: '已清除备注', tone: 'info' },
      });
    }
    const tags = extractTags(text);
    const saved: NoteRecord = {
      path: targetPath,
      note: text,
      tags,
      updated: new Date().toISOString(),
    };
    ctx.collections.set('notes', key, saved);
    return ctx.ui.detail({
      ...noteDetail(saved),
      toast: { title: '备注已保存', tone: 'success' },
    });
  }

  return page(ctx);
}
