function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

const MAX_DIRECTORY_READS = 128;
const MAX_SCAN_FILES = 320;
type ScanFile = { name: string; size: number; path: string[]; index: number; relative?: string[] };

export function matches(ctx: Files.Context) {
  if (ctx.action === 'scan-directory') return ctx.items.length === 1 && ctx.items[0].directory;
  return ctx.items.length >= 2 && ctx.items.every((item) => !item.directory);
}

export function background(ctx: Files.Context) {
  let total = 0;
  for (const item of ctx.items) total += item.size;
  return ctx.action === 'scan-directory' || ctx.items.length > 6 || total > 8 * 1024 * 1024;
}

function scanFiles(ctx: Files.Context): ScanFile[] | null {
  if (ctx.action !== 'scan-directory') {
    return ctx.items.map((item, index) => ({ ...item, index }));
  }
  const files: ScanFile[] = [];
  const folders: string[][] = [[]];
  const base = ctx.items[0].path;
  for (let i = 0; i < folders.length; i++) {
    if (ctx.jobs.cancelled()) return null;
    const folder = folders[i];
    const rows = folder.length ? ctx.files.list(0, folder) : ctx.files.list(0);
    for (const entry of rows) {
      const relative = [...folder, entry.name];
      if (entry.directory) {
        if (folders.length >= MAX_DIRECTORY_READS) return null;
        folders.push(relative);
      } else {
        if (files.length >= MAX_SCAN_FILES) return null;
        files.push({ name: entry.name, size: entry.size, path: [...base, ...relative], index: 0, relative });
      }
    }
  }
  return files;
}

export function run(ctx: Files.Context): Files.Result {
  const files = scanFiles(ctx);
  if (!files) {
    return ctx.ui.detail({
      title: '重复文件查找',
      body: '最多可扫描 ' + MAX_DIRECTORY_READS + ' 个目录与 ' + MAX_SCAN_FILES + ' 个文件，请选择更小的目录。',
      toast: { title: '目录扫描未完成', tone: 'warning' },
    });
  }

  const bySize: Record<string, number[]> = {};
  for (let i = 0; i < files.length; i++) {
    const item = files[i];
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
    return ctx.ui.list({
      title: '重复文件查找',
      empty: {
        title: '未发现重复文件',
        description:
          '已按大小快速筛查所选的 ' + files.length + ' 个文件，均无相同大小的候选文件。',
      },
      items: [],
      toast: { title: '未发现重复文件', tone: 'success' },
    });
  }

  const byHash: Record<string, number[]> = {};
  for (let i = 0; i < candidates.length; i++) {
    const idx = candidates[i];
    const file = files[idx];
    if (ctx.action !== 'scan-directory' || i % 16 === 0) {
      if (ctx.jobs.cancelled()) break;
      ctx.jobs.report(Math.floor((100 * i) / candidates.length), file.name);
    }
    const hash = file.relative ? ctx.files.hash(file.index, file.relative) : ctx.files.hash(file.index);
    if (!byHash[hash]) byHash[hash] = [];
    byHash[hash].push(idx);
  }
  ctx.jobs.report(100, '扫描完成');

  const sections: Files.ListSection[] = [];
  const reportLines: string[] = [];
  let groupNo = 0;
  let duplicateFiles = 0;
  let wastedBytes = 0;

  for (const hash of Object.keys(byHash)) {
    const indices = byHash[hash];
    if (indices.length < 2) continue;
    groupNo++;
    const size = files[indices[0]].size;
    const reclaimable = size * (indices.length - 1);
    duplicateFiles += indices.length - 1;
    wastedBytes += reclaimable;
    const shortHash = hash.slice(0, 12);

    reportLines.push(
      '[第 ' + groupNo + ' 组] ' + hash + ' (' + formatBytes(size) + ', ' + indices.length + ' 份)',
    );

    const groupItems: Files.ListItem[] = [];
    for (const idx of indices) {
      const item = files[idx];
      const fullPath = item.path && item.path.length ? '/' + item.path.join('/') : item.name;
      const parentDir = item.path && item.path.length > 1 ? item.path.slice(0, -1) : [];
      reportLines.push('  - ' + fullPath);
      groupItems.push({
        id: groupNo + '-' + idx,
        title: clip(item.name, 256),
        subtitle: clip(fullPath, 256),
        icon: 'file',
        tags: [
          { text: formatBytes(size), tone: 'neutral' },
          { text: shortHash, tone: 'warning' },
        ],
        action: { label: '打开目录', navigate: parentDir },
        detail: {
          title: clip(item.name, 256),
          subtitle: '第 ' + groupNo + ' 组重复文件（共 ' + indices.length + ' 份）',
          metadata: [
            { label: '路径', value: clip(fullPath, 4096), copy: true },
            { label: '单份大小', value: formatBytes(size) + '（' + size + ' 字节）' },
            { label: 'SHA-256', value: hash, copy: true },
            {
              label: '本组可释放',
              value: formatBytes(reclaimable),
              tags: [{ text: '多余 ' + (indices.length - 1) + ' 份', tone: 'warning' }],
            },
          ],
          actions: [
            { label: '打开所在目录', navigate: parentDir, primary: true },
            { label: '复制 SHA-256', copy: hash },
          ],
        },
      });
    }

    if (sections.length < 64) {
      sections.push({
        title: '第 ' + groupNo + ' 组 · ' + indices.length + ' 份相同',
        subtitle:
          '单份 ' +
          formatBytes(size) +
          ' · 可释放 ' +
          formatBytes(reclaimable) +
          ' · ' +
          shortHash,
        items: groupItems,
      });
    }
  }

  if (sections.length === 0) {
    return ctx.ui.list({
      title: '重复文件查找',
      empty: {
        title: '未发现重复文件',
        description:
          '已通过 SHA-256 校验 ' + candidates.length + ' 个同大小候选文件，未发现内容重复的文件。',
      },
      items: [],
      toast: { title: '未发现重复文件', tone: 'success' },
    });
  }

  const report = reportLines.join('\n');
  return ctx.ui.list({
    title:
      '重复文件 · ' +
      groupNo +
      ' 组（多余 ' +
      duplicateFiles +
      ' 份，可释放 ' +
      formatBytes(wastedBytes) +
      '）',
    searchPlaceholder: '按文件名、路径或哈希筛选…',
    empty: { title: '未发现重复文件' },
    sections,
    actions:
      report && report.length <= 65536
        ? [{ label: '复制重复清单', copy: report, primary: true }]
        : undefined,
  });
}
