function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

export function background(ctx: Files.Context) {
  return ctx.items.some(item => item.directory);
}

export function run(ctx: Files.Context) {
  let total = 0;
  let count = 0;
  for (let index = 0; index < ctx.items.length; index++) {
    if (ctx.jobs.cancelled()) break;
    const item = ctx.items[index];
    ctx.jobs.report(Math.floor(100 * index / ctx.items.length), item.name);
    if (item.directory) {
      const stat = ctx.files.stat(index);
      total += stat.size;
      count += stat.files;
    } else {
      total += item.size;
      count++;
    }
  }
  ctx.jobs.report(100, '统计完成');
  return ctx.ui.message(count + ' 个文件，共 ' + formatBytes(total) + '（' + total + ' 字节）', '所选项目大小');
}
