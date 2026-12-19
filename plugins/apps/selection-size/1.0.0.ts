export function background(ctx: Files.Context) {
  return ctx.items.some(item => item.directory);
}

export function run(ctx: Files.Context) {
  let total = 0;
  let count = 0;
  ctx.items.forEach((item, index) => {
    ctx.jobs.report(Math.floor(100 * index / ctx.items.length), item.name);
    if (item.directory) {
      const stat = ctx.files.stat(index);
      total += stat.size;
      count += stat.files;
    } else {
      total += item.size;
      count++;
    }
  });
  ctx.jobs.report(100, '统计完成');
  return ctx.ui.message(count + ' 个文件，共 ' + total + ' 字节', '所选项目大小');
}
