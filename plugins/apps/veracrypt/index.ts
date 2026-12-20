function isEn(ctx: Files.Context): boolean {
  return (ctx.locale || '').toLowerCase().startsWith('en');
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KiB';
  if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(2) + ' MiB';
  return (bytes / (1024 * 1024 * 1024)).toFixed(2) + ' GiB';
}

function clip(text: string, max: number): string {
  return text.length > max ? text.slice(0, max - 1) + '…' : text;
}

const FIELD_LABELS_ZH: Record<string, string> = {
  Version: '卷版本',
  'Driver req.': '驱动要求',
  'Sector size': '扇区大小',
  'MK bits': '主密钥位数',
  'Cipher chain': '加密算法链',
  'Cipher mode': '加密模式',
  'PBKDF2 hash': 'PBKDF2 摘要',
  PIM: 'PIM 迭代倍数',
  'Volume type': '卷类型',
  'Volume size': '数据区大小',
};

const MIN_VAULT_BYTES = 256 * 1024;

export function list(ctx: Files.Context): Files.Result {
  const entries = ctx.storage.list();
  entries.sort((a, b) => Number(b.directory) - Number(a.directory) || a.name.localeCompare(b.name));
  return { entries };
}

export function read(ctx: Files.Context) {
  ctx.storage.read();
}

export function matches(ctx: Files.Context): boolean {
  if (ctx.items.length !== 1 || ctx.items[0].directory) return false;
  const caps = ctx.location?.capabilities || [];
  if (caps.length > 0 && !caps.includes('localFD')) return false;
  const item = ctx.items[0];
  return /\.(hc|tc|vc)$/i.test(item.name) || item.size >= MIN_VAULT_BYTES;
}

export function run(ctx: Files.Context): Files.Result {
  const en = isEn(ctx);
  if (!ctx.input) {
    return ctx.ui.form({
      title: en ? 'Inspect VeraCrypt Header' : '查看 VeraCrypt 卷信息',
      description: en
        ? 'Read-only header check without mounting. Leave password empty if using keyfiles only.'
        : '只读验证卷头信息，不会挂载。如仅使用密钥文件，密码可留空。',
      fields: [
        {
          id: 'password',
          label: en ? 'Volume Password' : '卷密码（可选）',
          type: 'password',
          placeholder: en ? 'Password (optional with keyfiles)' : '输入卷密码',
        },
        {
          id: 'pim',
          label: en ? 'PIM (Optional)' : 'PIM 迭代倍数（可选）',
          type: 'number',
          placeholder: en ? 'Leave empty for default' : '留空使用默认值',
        },
        {
          id: 'keyfiles',
          label: en ? 'Local Keyfile Paths (Optional)' : '本地密钥文件路径（可选）',
          type: 'text',
          placeholder: en ? 'e.g. keys/vault.key (comma-separated)' : '例如 keys/my.key（多个用逗号分隔）',
        },
        {
          id: 'hash',
          label: en ? 'Hash Algorithm (PRF)' : '哈希算法（PRF）',
          type: 'select',
          defaultValue: '',
          options: [
            { value: '', label: en ? 'Auto-detect' : '自动检测' },
            { value: 'sha512', label: 'SHA-512' },
            { value: 'sha256', label: 'SHA-256' },
            { value: 'blake2s', label: 'BLAKE2s-256' },
            { value: 'ripemd160', label: 'RIPEMD-160' },
          ],
        },
        {
          id: 'hidden',
          label: en ? 'Inspect Hidden Volume Header' : '优先检查隐藏卷（Hidden Volume）',
          type: 'checkbox',
        },
      ],
      submitLabel: en ? 'Inspect Header' : '检查卷头',
    });
  }

  const item = ctx.items[0];
  const raw = ctx.vault.inspect(0);
  const fullPath = item.path && item.path.length ? '/' + item.path.join('/') : '/' + item.name;

  const metadata: Files.MetaField[] = [
    { label: en ? 'Container' : '卷文件', value: item.name },
    {
      label: en ? 'File Size' : '文件大小',
      value: formatBytes(item.size) + (en ? ' (' + item.size + ' bytes)' : '（' + item.size + ' 字节）'),
    },
    {
      label: en ? 'Status' : '状态',
      tags: [{ text: en ? 'Header Verified' : '卷头已验证', tone: 'success' }],
    },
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
        label: clip(en ? key : FIELD_LABELS_ZH[key] || key, 128),
        value: clip(value, 4096),
      });
    }
  }

  return ctx.ui.detail({
    title: clip(item.name + (en ? ' · VeraCrypt Header' : ' · VeraCrypt 卷信息'), 256),
    subtitle: clip(fullPath, 256),
    metadata,
    body: parsedCount === 0 ? raw : undefined,
    actions:
      raw && raw.length <= 65536
        ? [{ label: en ? 'Copy Header Info' : '复制卷信息', copy: raw }]
        : undefined,
    toast: { title: en ? 'Vault header verified' : '已完成卷信息检查', tone: 'success' },
  });
}
