function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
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
    return (
      ctx.items.length === 1 &&
      !ctx.items[0].directory &&
      /\.(zip|tar|tgz|tar\.gz|7z|rar)$/i.test(ctx.items[0].name)
    );
  }
  return ctx.items.length > 0;
}

export function background(ctx: Files.Context) {
  if (ctx.action === 'rank') return ctx.items.some((item) => item.directory);
  return false;
}

export function run(ctx: Files.Context) {
  const top = Math.max(5, Math.min(40, Number(ctx.profile.top || 30)));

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
      .map((ext) => ({ ext, count: byExt[ext].count, size: byExt[ext].size }))
      .sort((a, b) => b.size - a.size || b.count - a.count)
      .slice(0, top);
    const metadata: Files.MetaField[] = sorted.map((item) => {
      const pct = totalSize > 0 ? Math.round((item.size / totalSize) * 1000) / 10 : 0;
      return {
        label: item.ext + '（' + item.count + '）',
        progress: pct,
        value: formatBytes(item.size) + ' · ' + pct.toFixed(1) + '%',
      };
    });
    const dirPath =
      ctx.items[0].path && ctx.items[0].path.length ? ctx.items[0].path : [ctx.items[0].name];
    return ctx.ui.detail({
      title: ctx.items[0].name + ' · 类型分布',
      subtitle:
        '当前层共 ' +
        fileCount +
        ' 个文件、' +
        folderCount +
        ' 个文件夹，总计 ' +
        formatBytes(totalSize),
      metadata: metadata.length ? metadata : [{ label: '统计', value: '目录内暂无文件' }],
      actions: [{ label: '打开此目录', navigate: dirPath, primary: true }],
    });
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
      .map((ext) => ({ ext, count: byExt[ext].count, size: byExt[ext].size }))
      .sort((a, b) => b.size - a.size)
      .slice(0, top);
    const metadata: Files.MetaField[] = sorted.map((item) => {
      const pct = total > 0 ? Math.round((item.size / total) * 1000) / 10 : 0;
      return {
        label: item.ext + '（' + item.count + '）',
        progress: pct,
        value: formatBytes(item.size) + ' · ' + pct.toFixed(1) + '%',
      };
    });
    return ctx.ui.detail({
      title: ctx.items[0].name + ' · 压缩包构成',
      subtitle: '包含 ' + files + ' 个文件、' + dirs + ' 个目录，展开估算 ' + formatBytes(total),
      metadata: metadata.length ? metadata : [{ label: '构成', value: '压缩包为空' }],
    });
  }

  const measured: { name: string; path: string[]; directory: boolean; size: number; files: number }[] = [];
  let grandTotal = 0;
  for (let i = 0; i < ctx.items.length; i++) {
    if (ctx.jobs.cancelled()) break;
    const item = ctx.items[i];
    ctx.jobs.report(Math.floor((100 * i) / ctx.items.length), item.name);
    const itemPath = item.path && item.path.length ? item.path : [item.name];
    if (item.directory) {
      const st = ctx.files.stat(i);
      measured.push({ name: item.name, path: itemPath, directory: true, size: st.size, files: st.files });
      grandTotal += st.size;
    } else {
      measured.push({ name: item.name, path: itemPath, directory: false, size: item.size, files: 1 });
      grandTotal += item.size;
    }
  }
  ctx.jobs.report(100, '分析完成');

  measured.sort((a, b) => b.size - a.size);
  const items: Files.ListItem[] = measured.slice(0, top).map((m, idx) => {
    const pct = grandTotal > 0 ? Math.round((m.size / grandTotal) * 1000) / 10 : 0;
    const navDir = m.directory ? m.path : m.path.slice(0, -1);
    return {
      id: String(idx),
      title: m.name,
      subtitle: formatBytes(m.size) + ' · ' + pct.toFixed(1) + '%（' + m.files + ' 文件）',
      icon: m.directory ? 'folder' : 'file',
      tags: [
        { text: pct.toFixed(1) + '%', tone: pct >= 40 ? 'warning' : 'accent' },
        { text: formatBytes(m.size), tone: 'neutral' },
      ],
      action: { label: m.directory ? '进入目录' : '打开目录', navigate: navDir },
    };
  });
  return ctx.ui.list({
    title:
      '空间占用排行 · 合计 ' +
      formatBytes(grandTotal) +
      '（' +
      measured.reduce((s, m) => s + m.files, 0) +
      ' 文件）',
    searchPlaceholder: '按名称筛选排行…',
    empty: { title: '暂无数据' },
    items,
  });
}
