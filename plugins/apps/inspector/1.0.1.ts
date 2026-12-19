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

export function run(ctx: Files.Context) {
  if (ctx.action === 'clear') {
    for (const row of ctx.collections.list('recent', { limit: 100 }))
      ctx.collections.delete('recent', row.key);
    return ctx.ui.message('已清空插件记录');
  }
  if (ctx.items.length)
    return ctx.ui.table(
      ['名称', '文件版本'],
      ctx.items.map((item) => [item.name, item.version || '—']),
    );
  return page(ctx);
}

export function settings(ctx: Files.Context) {
  const n = Number(ctx.profile.limit);
  if (!Number.isInteger(n) || n < 1 || n > 80) throw Error('Invalid limit');
}

export function page(ctx: Files.Context) {
  const rows = ctx.collections
    .list<string[]>('recent', { limit: 100 })
    .reverse()
    .slice(0, Number(ctx.profile.limit || 20));
  const labels: Record<string, string> = {
    created: '新建',
    updated: '编辑',
    moved: '移动',
    trashed: '移入回收站',
    restored: '恢复',
    jobCompleted: '任务完成',
    jobFailed: '任务未完成',
  };
  const display = rows.map((row) => {
    const [time, type, detail] = row.value;
    return [time.slice(0, 19).replace('T', ' '), labels[type] || type, detail || '—'];
  });
  return ctx.ui.table(['时间 (UTC)', '操作', '路径或任务'], display, '最近文件活动');
}
