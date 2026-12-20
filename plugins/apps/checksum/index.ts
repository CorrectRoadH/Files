function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

export function matches(ctx: Files.Context) {
  return ctx.items.length > 0 && ctx.items.every(item => !item.directory);
}

export function background(ctx: Files.Context) {
  return ctx.items.length > 1 || (ctx.items.length === 1 && ctx.items[0].size > 8 * 1024 * 1024);
}

export function run(ctx: Files.Context): Files.Result {
  const listItems: Files.ListItem[] = [];
  const summaryLines: string[] = [];

  for (let index = 0; index < ctx.items.length; index++) {
    if (ctx.jobs.cancelled()) break;
    const item = ctx.items[index];
    ctx.jobs.report(Math.floor((100 * index) / ctx.items.length), item.name);
    const hash = ctx.files.hash(index);
    const fullPath = item.path && item.path.length ? '/' + item.path.join('/') : item.name;
    summaryLines.push(hash + '  ' + item.name);

    const metadata: Files.MetaField[] = [
      { label: 'SHA-256', value: hash, copy: true },
      { label: '文件大小', value: formatBytes(item.size) + '（' + item.size + ' 字节）' },
      { label: '路径', value: clip(fullPath, 4096), copy: true },
      { label: '算法', tags: [{ text: 'SHA-256', tone: 'success' }] },
    ];

    listItems.push({
      id: String(index),
      title: clip(item.name, 256),
      subtitle: clip(hash, 256),
      icon: 'check',
      tags: [{ text: formatBytes(item.size), tone: 'neutral' }],
      action: { label: '复制 SHA-256', copy: hash },
      detail: {
        title: clip(item.name, 256),
        subtitle: clip(fullPath, 256),
        body: hash,
        code: true,
        metadata,
      },
    });
  }

  ctx.jobs.report(100, '校验完成');
  const summary = summaryLines.join('\n');

  return ctx.ui.list({
    title: 'SHA-256 校验（' + listItems.length + ' 项）',
    searchPlaceholder: '按文件名或哈希前缀筛选…',
    empty: { title: '没有可校验的文件' },
    items: listItems,
    actions:
      summary && summary.length <= 65536
        ? [{ label: '复制全部校验结果', copy: summary, primary: true }]
        : undefined,
  });
}
