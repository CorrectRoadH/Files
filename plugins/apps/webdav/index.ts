export function list(ctx: Files.Context): Files.Result {
  const entries = ctx.storage.list();
  entries.sort((a, b) => Number(b.directory) - Number(a.directory) || a.name.localeCompare(b.name));
  return { entries };
}

export function read(ctx: Files.Context) {
  ctx.storage.read();
}
