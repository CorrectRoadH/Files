function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

export function matches(ctx: Files.Context) {
  return ctx.items.length >= 2 && ctx.items.every(item => !item.directory);
}

export function background(ctx: Files.Context) {
  let total = 0;
  for (const item of ctx.items) total += item.size;
  return ctx.items.length > 6 || total > 8 * 1024 * 1024;
}

export function run(ctx: Files.Context) {
  const bySize: Record<string, number[]> = {};
  for (let i = 0; i < ctx.items.length; i++) {
    const item = ctx.items[i];
    if (item.directory || item.size <= 0) continue;
    const key = String(item.size);
    if (!bySize[key]) bySize[key] = [];
    bySize[key].push(i);
  }

  const candidates: number[] = [];
  for (const key of Object.keys(bySize)) {
    if (bySize[key].length >= 2) {
      for (const idx of bySize[key]) candidates.push(idx);
    }
  }

  if (candidates.length === 0) {
    ctx.jobs.report(100, '扫描完成');
    return ctx.ui.message('所选的 ' + ctx.items.length + ' 个文件中没有发现重复文件（按大小快速筛查已排除）。', '重复文件查找');
  }

  const byHash: Record<string, number[]> = {};
  for (let i = 0; i < candidates.length; i++) {
    if (ctx.jobs.cancelled()) break;
    const idx = candidates[i];
    ctx.jobs.report(Math.floor((100 * i) / candidates.length), ctx.items[idx].name);
    const hash = ctx.files.hash(idx);
    if (!byHash[hash]) byHash[hash] = [];
    byHash[hash].push(idx);
  }
  ctx.jobs.report(100, '扫描完成');

  const rows: string[][] = [];
  let groupNo = 0;
  let duplicateFiles = 0;
  let wastedBytes = 0;

  for (const hash of Object.keys(byHash)) {
    const indices = byHash[hash];
    if (indices.length < 2) continue;
    groupNo++;
    const size = ctx.items[indices[0]].size;
    duplicateFiles += indices.length - 1;
    wastedBytes += size * (indices.length - 1);
    const shortHash = hash.slice(0, 12);
    for (const idx of indices) {
      rows.push([
        '#' + groupNo,
        ctx.items[idx].name,
        formatBytes(size),
        shortHash,
      ]);
    }
  }

  if (rows.length === 0) {
    return ctx.ui.message('已校验 ' + candidates.length + ' 个同大小候选文件，未发现内容完全相同的重复文件。', '重复文件查找');
  }

  rows.push([
    '汇总',
    groupNo + ' 组重复，共多余 ' + duplicateFiles + ' 份',
    '可释放 ' + formatBytes(wastedBytes),
    'SHA-256 精确匹配',
  ]);
  return ctx.ui.table(['分组', '文件名', '单份大小', 'SHA-256 前缀'], rows, '重复文件查找结果');
}
