function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

export function background(ctx: Files.Context) {
  return ctx.items.some(item => item.directory);
}

export function run(ctx: Files.Context): Files.Result {
  let total = 0;
  let fileCount = 0;
  let folderCount = 0;
  let selectedFolders = 0;
  let largestName = '';
  let largestSize = -1;
  let largestIsDir = false;

  for (let index = 0; index < ctx.items.length; index++) {
    if (ctx.jobs.cancelled()) break;
    const item = ctx.items[index];
    ctx.jobs.report(Math.floor((100 * index) / ctx.items.length), item.name);
    let itemSize = 0;
    if (item.directory) {
      const stat = ctx.files.stat(index);
      itemSize = stat.size;
      total += stat.size;
      fileCount += stat.files;
      folderCount += 1 + (stat.folders || 0);
      selectedFolders++;
    } else {
      itemSize = item.size;
      total += item.size;
      fileCount++;
    }
    if (itemSize > largestSize) {
      largestSize = itemSize;
      largestName = item.name;
      largestIsDir = item.directory;
    }
  }

  ctx.jobs.report(100, '统计完成');

  const largestPct =
    total > 0 && largestSize >= 0
      ? Math.max(0, Math.min(100, Math.round((largestSize / total) * 1000) / 10))
      : undefined;

  const summary =
    '所选 ' +
    ctx.items.length +
    ' 项：总大小 ' +
    formatBytes(total) +
    '（' +
    total +
    ' 字节），文件 ' +
    fileCount +
    ' 个，文件夹 ' +
    folderCount +
    ' 个' +
    (largestName ? '，最大项 ' + largestName + '（' + formatBytes(largestSize) + '）' : '');

  return ctx.ui.grid({
    title: '所选项目大小（' + ctx.items.length + ' 项）',
    columns: 2,
    items: [
      {
        title: '总大小',
        value: formatBytes(total),
        subtitle: total + ' 字节',
        icon: 'archive',
        tags: [{ text: ctx.items.length + ' 项已选', tone: 'accent' }],
        action: { label: '复制总大小', copy: formatBytes(total) + ' (' + total + ' bytes)' },
      },
      {
        title: '文件数量',
        value: String(fileCount),
        subtitle: fileCount === 0 ? '未包含文件' : '含所选目录内全部文件',
        icon: 'file',
      },
      {
        title: '文件夹数量',
        value: String(folderCount),
        subtitle: selectedFolders > 0 ? '含所选 ' + selectedFolders + ' 个目录及子目录' : '未选择文件夹',
        icon: 'folder',
      },
      {
        title: '最大项目',
        value: largestName ? formatBytes(largestSize) : '—',
        subtitle: largestName ? clip(largestName, 120) : '暂无项目',
        icon: largestIsDir ? 'folder' : 'info',
        progress: largestPct,
      },
    ],
    actions: [
      { label: '复制统计摘要', copy: summary, primary: true },
      { label: '复制总字节数', copy: String(total) },
    ],
  });
}
