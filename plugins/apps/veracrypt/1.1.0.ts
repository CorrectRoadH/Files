function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

const FIELD_LABELS: Record<string, string> = {
  Version: '卷版本',
  'Driver req.': '驱动要求',
  'Sector size': '扇区大小',
  'MK bits': '主密钥位数',
  'Cipher chain': '加密算法链',
  'Cipher mode': '加密模式',
  'PBKDF2 hash': 'PBKDF2 摘要',
};

export function matches(ctx: Files.Context) {
  return ctx.items.length === 1 && !ctx.items[0].directory && /\.hc$/i.test(ctx.items[0].name);
}

export function run(ctx: Files.Context): Files.Result {
  if (!ctx.input) {
    return ctx.ui.prompt('输入卷密码以查看卷信息。不会挂载或保存口令。', true);
  }
  const item = ctx.items[0];
  const raw = ctx.vault.inspect(0);
  const fullPath = item.path && item.path.length ? '/' + item.path.join('/') : '/' + item.name;

  const metadata: Files.MetaField[] = [
    { label: '卷文件', value: item.name },
    { label: '文件大小', value: formatBytes(item.size) + '（' + item.size + ' 字节）' },
    { label: '状态', tags: [{ text: '口令已验证（只读，未挂载）', tone: 'success' }] },
  ];

  let parsedCount = 0;
  for (const line of raw.split(/\r?\n/)) {
    const colon = line.indexOf(':');
    if (colon <= 0) continue;
    const key = line.slice(0, colon).trim();
    const value = line.slice(colon + 1).trim();
    if (!key || !value) continue;
    parsedCount++;
    if (metadata.length < 48) {
      metadata.push({
        label: clip(FIELD_LABELS[key] || key, 128),
        value: clip(value, 4096),
      });
    }
  }

  return ctx.ui.detail({
    title: clip(item.name + ' · VeraCrypt 卷信息', 256),
    subtitle: clip(fullPath, 256),
    metadata,
    body: parsedCount === 0 ? raw : undefined,
    actions: raw && raw.length <= 65536 ? [{ label: '复制卷信息', copy: raw }] : undefined,
    toast: { title: '已完成卷信息只读检查', tone: 'success' },
  });
}
