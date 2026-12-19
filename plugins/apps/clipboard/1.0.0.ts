export function run(ctx: Files.Context) {
  const names = ctx.items.map(item => ctx.action === 'name' ? item.name : '/' + item.path.join('/'));
  return ctx.ui.copy(names.length ? names.join('\n') : '/' + ctx.directory.join('/'), '复制到剪贴板');
}
