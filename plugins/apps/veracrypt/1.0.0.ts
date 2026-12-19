export function run(ctx: Files.Context) {
  if (!ctx.input) return ctx.ui.prompt('输入卷密码以查看卷信息。不会挂载或保存口令。', true);
  return ctx.ui.message(ctx.vault.inspect(0), '卷信息');
}
