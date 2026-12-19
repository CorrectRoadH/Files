function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function bar(ratio: number): string {
  const clamped = Math.max(0, Math.min(1, ratio));
  const filled = Math.round(clamped * 10);
  return '█'.repeat(filled) + '░'.repeat(10 - filled) + ' ' + (clamped * 100).toFixed(1) + '%';
}

function extOf(name: string): string {
  const idx = name.lastIndexOf('.');
  if (idx <= 0 || idx === name.length - 1) return '(无后缀)';
  return name.slice(idx).toLowerCase();
}

export function settings(ctx: Files.Context) {
  const limit = Number(ctx.profile.top || 30);
  if (!Number.isInteger(limit) || limit < 5 || limit > 200) {
    throw Error('显示上限需在 5 到 200 之间');
  }
}

export function matches(ctx: Files.Context) {
  if (ctx.action === 'dir-types') {
    return ctx.items.length === 1 && ctx.items[0].directory;
  }
  if (ctx.action === 'archive-report') {
    return ctx.items.length === 1 && !ctx.items[0].directory && /\.(zip|tar|tgz|tar\.gz|7z|rar)$/i.test(ctx.items[0].name);
  }
  return ctx.items.length > 0;
}

export function background(ctx: Files.Context) {
  if (ctx.action === 'rank') return ctx.items.some(item => item.directory);
  return false;
}

export function run(ctx: Files.Context) {
  const top = Math.max(5, Math.min(200, Number(ctx.profile.top || 30)));

  if (ctx.action === 'dir-types') {
    const entries = ctx.files.list(0);
    const byExt: Record<string, { count: number; size: number }> = {};
    let totalSize = 0;
    let folderCount = 0;
    let fileCount = 0;
    for (const e of entries) {
      if (e.directory) {
        folderCount++;
        continue;
      }
      fileCount++;
      totalSize += e.size;
      const ext = extOf(e.name);
      if (!byExt[ext]) byExt[ext] = { count: 0, size: 0 };
      byExt[ext].count++;
      byExt[ext].size += e.size;
    }
    const sorted = Object.keys(byExt)
      .map(ext => ({ ext, count: byExt[ext].count, size: byExt[ext].size }))
      .sort((a, b) => b.size - a.size || b.count - a.count)
      .slice(0, top);
    const rows = sorted.map(item => [
      item.ext,
      String(item.count),
      formatBytes(item.size),
      totalSize > 0 ? bar(item.size / totalSize) : '—',
    ]);
    rows.push(['总计', fileCount + ' 文件 / ' + folderCount + ' 目录', formatBytes(totalSize), '当前层']);
    return ctx.ui.table(['扩展名', '数量', '大小', '占比'], rows, ctx.items[0].name + ' · 类型分布');
  }

  if (ctx.action === 'archive-report') {
    const entries = ctx.files.archive(0);
    const byExt: Record<string, { count: number; size: number }> = {};
    let total = 0;
    let files = 0;
    let dirs = 0;
    for (const e of entries) {
      if (e.directory) {
        dirs++;
        continue;
      }
      files++;
      total += e.size;
      const ext = extOf(e.name);
      if (!byExt[ext]) byExt[ext] = { count: 0, size: 0 };
      byExt[ext].count++;
      byExt[ext].size += e.size;
    }
    const sorted = Object.keys(byExt)
      .map(ext => ({ ext, count: byExt[ext].count, size: byExt[ext].size }))
      .sort((a, b) => b.size - a.size)
      .slice(0, top);
    const rows = sorted.map(item => [
      item.ext,
      String(item.count),
      formatBytes(item.size),
      total > 0 ? bar(item.size / total) : '—',
    ]);
    rows.push(['总计', files + ' 文件 / ' + dirs + ' 目录', formatBytes(total), '展开估算']);
    return ctx.ui.table(['类型', '文件数', '展开大小', '占比'], rows, ctx.items[0].name + ' · 压缩包构成');
  }

  const measured: { name: string; kind: string; size: number; files: number }[] = [];
  let grandTotal = 0;
  for (let i = 0; i < ctx.items.length; i++) {
    if (ctx.jobs.cancelled()) break;
    const item = ctx.items[i];
    ctx.jobs.report(Math.floor((100 * i) / ctx.items.length), item.name);
    if (item.directory) {
      const st = ctx.files.stat(i);
      measured.push({ name: item.name, kind: '目录', size: st.size, files: st.files });
      grandTotal += st.size;
    } else {
      measured.push({ name: item.name, kind: '文件', size: item.size, files: 1 });
      grandTotal += item.size;
    }
  }
  ctx.jobs.report(100, '分析完成');

  measured.sort((a, b) => b.size - a.size);
  const rows = measured.slice(0, top).map(m => [
    m.name,
    m.kind,
    String(m.files),
    formatBytes(m.size),
    grandTotal > 0 ? bar(m.size / grandTotal) : '—',
  ]);
  rows.push(['总计', measured.length + ' 项', String(measured.reduce((s, m) => s + m.files, 0)), formatBytes(grandTotal), '100%']);
  return ctx.ui.table(['名称', '类型', '文件数', '空间占用', '占比'], rows, '空间占用排行');
}
