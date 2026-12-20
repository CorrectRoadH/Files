function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

const EVENT_META: Record<
  string,
  { label: string; icon: Files.IconName; tone: Files.TagTone }
> = {
  created: { label: '新建', icon: 'file', tone: 'success' },
  updated: { label: '编辑', icon: 'code', tone: 'accent' },
  moved: { label: '移动', icon: 'folder', tone: 'accent' },
  trashed: { label: '移入回收站', icon: 'alert', tone: 'warning' },
  restored: { label: '恢复', icon: 'clock', tone: 'success' },
  jobCompleted: { label: '任务完成', icon: 'check', tone: 'success' },
  jobFailed: { label: '任务未完成', icon: 'alert', tone: 'danger' },
};

function itemDetail(item: Files.Item): Files.DetailSpec {
  const fullPath = item.path && item.path.length ? '/' + item.path.join('/') : '/' + item.name;
  const metadata: Files.MetaField[] = [
    {
      label: '类型',
      tags: [{ text: item.directory ? '文件夹' : '文件', tone: item.directory ? 'accent' : 'neutral' }],
    },
    { label: '路径', value: clip(fullPath, 4096), copy: true },
  ];
  if (!item.directory) {
    metadata.push({
      label: '大小',
      value: formatBytes(item.size) + '（' + item.size + ' 字节）',
    });
  }
  metadata.push({
    label: '版本标识',
    value: item.version || '—',
    copy: Boolean(item.version),
  });
  if (item.modified) {
    metadata.push({
      label: '修改时间',
      value: new Date(item.modified).toISOString().slice(0, 19).replace('T', ' ') + ' UTC',
    });
  }
  const actions: Files.ActionItem[] = [];
  if (item.version) {
    actions.push({ label: '复制版本标识', copy: item.version, primary: true });
  }
  actions.push({ label: '复制路径', copy: fullPath });
  return {
    title: clip(item.name, 256),
    subtitle: clip(fullPath, 256),
    metadata,
    actions,
  };
}

export function onEvent(ctx: Files.Context) {
  const event = ctx.event;
  if (!event) return;
  const now = Date.now();
  const key = String(now) + '-' + String(Math.random()).slice(2, 8);
  const from = (event.path || []).join('/');
  const to = (event.destination || []).join('/');
  const detail = event.action || (from && to && from !== to ? from + ' → ' + to : to || from);
  ctx.collections.set('recent', key, [String(new Date(now).toISOString()), event.type, detail]);
  const recent = ctx.collections.list('recent', { limit: 100 });
  for (const row of recent.slice(0, Math.max(0, recent.length - 80)))
    ctx.collections.delete('recent', row.key);
}

export function settings(ctx: Files.Context) {
  const n = Number(ctx.profile.limit);
  if (!Number.isInteger(n) || n < 1 || n > 80) throw Error('显示记录数需为 1 到 80 的整数');
}

export function page(ctx: Files.Context): Files.Result {
  const limit = Math.max(1, Math.min(80, Number(ctx.profile.limit || 20)));
  const rows = ctx.collections.list<string[]>('recent', { limit: 100 }).reverse().slice(0, limit);

  const items: Files.ListItem[] = rows.map(row => {
    const [rawTime = '', type = '', detail = ''] = row.value;
    const meta = EVENT_META[type] || { label: type || '事件', icon: 'info' as const, tone: 'neutral' as const };
    const formattedTime = rawTime ? rawTime.slice(0, 19).replace('T', ' ') + ' UTC' : '—';
    const title = detail ? clip(detail, 256) : meta.label;
    return {
      id: clip(row.key, 128),
      title,
      subtitle: formattedTime,
      icon: meta.icon,
      tags: [{ text: meta.label, tone: meta.tone }],
      detail: {
        title: meta.label,
        subtitle: formattedTime,
        metadata: [
          { label: '事件类型', value: type || '—', tags: [{ text: meta.label, tone: meta.tone }] },
          { label: '路径或任务', value: detail ? clip(detail, 4096) : '—', copy: Boolean(detail) },
          { label: '发生时间', value: formattedTime },
        ],
      },
    };
  });

  return ctx.ui.list({
    title: '最近文件活动（' + items.length + ' 条）',
    searchPlaceholder: '按操作类型、路径或任务筛选…',
    empty: {
      title: '暂无文件活动记录',
      description: '新建、编辑、移动、移入回收站或执行后台任务后将自动记录在此。',
    },
    items,
  });
}

export function run(ctx: Files.Context): Files.Result {
  if (ctx.action === 'clear') {
    const rows = ctx.collections.list('recent', { limit: 100 });
    for (const row of rows) ctx.collections.delete('recent', row.key);
    return ctx.ui.detail({
      title: '文件活动',
      body: rows.length > 0 ? '已清空 ' + rows.length + ' 条活动记录。' : '当前没有可清空的活动记录。',
      toast: { title: '已清空活动记录', tone: 'info' },
    });
  }
  if (ctx.items.length === 1) {
    return ctx.ui.detail(itemDetail(ctx.items[0]));
  }
  if (ctx.items.length > 1) {
    const items: Files.ListItem[] = ctx.items.map((item, idx) => ({
      id: String(idx),
      title: clip(item.name, 256),
      subtitle: clip(item.version || '—', 256),
      icon: item.directory ? 'folder' : 'file',
      tags: [
        item.directory
          ? { text: '文件夹', tone: 'accent' }
          : { text: formatBytes(item.size), tone: 'neutral' },
      ],
      action: item.version ? { label: '复制版本标识', copy: item.version } : undefined,
      detail: itemDetail(item),
    }));
    return ctx.ui.list({
      title: '文件版本标识（' + items.length + ' 项）',
      searchPlaceholder: '按文件名或版本标识筛选…',
      items,
    });
  }
  return page(ctx);
}
