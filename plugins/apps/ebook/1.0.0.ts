export function match(ctx: Files.Context) {
  return !!ctx.target && /\.epub$/i.test(ctx.target.name);
}
export function onOpen(ctx: Files.Context) {
  const key = ctx.items[0].version || 'last';
  const saved = ctx.store.get<number>(key) || 0;
  const chapter = ctx.input === '' ? saved : Number(ctx.input);
  const result = ctx.files.ebook(0, chapter);
  if (chapter !== saved) ctx.store.set(key, chapter);
  return result;
}
export function onBeforeClose() {
  return { preventClose: false };
}
export function onClose(ctx: Files.Context) {
  ctx.store.set('lastClosed', Date.now());
}
