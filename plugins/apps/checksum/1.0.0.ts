export function matches(ctx: Files.Context) {
  return ctx.items.length > 0 && ctx.items.every(item => !item.directory);
}

export function background(ctx: Files.Context) {
  return ctx.items.length > 1 || ctx.items[0].size > 8 * 1024 * 1024;
}

export function run(ctx: Files.Context) {
  const rows = ctx.items.map((item, index) => {
    ctx.jobs.report(Math.floor(100 * index / ctx.items.length), item.name);
    return [item.name, ctx.files.hash(index)];
  });
  ctx.jobs.report(100, '校验完成');
  return ctx.ui.table(['文件', 'SHA-256'], rows, '文件校验');
}
