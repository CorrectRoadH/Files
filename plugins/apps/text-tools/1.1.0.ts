const MAX_TEXT_BYTES = 1024 * 1024;

function isTextFile(name: string): boolean {
  return (
    /^(?:dockerfile|makefile|license|readme|changelog|\.env(?:\..*)?)$/i.test(name) ||
    /\.(?:txt|mdx?|markdown|log|csv|tsv|srt|vtt|ass|lrc|ini|cfg|conf|properties|env|gitignore|gitattributes|editorconfig|json[cl5]?|ya?ml|toml|xml|svg|html?|css|scss|less|vue|svelte|[cm]?[jt]sx?|py|go|mod|sum|rs|rb|php|java|kt|swift|lua|sql|sh|bash|zsh|fish|ps1|c|cc|cpp|h|hpp|cs|r|pl|dart|scala|tex|diff|patch)$/i.test(
      name,
    )
  );
}

function countStats(text: string) {
  const lines = text.length === 0 ? 0 : text.split(/\r?\n/).length;
  const nonEmpty = text.length === 0 ? 0 : text.split(/\r?\n/).filter(l => l.trim() !== '').length;
  let cjk = 0;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code >= 0x4e00 && code <= 0x9fff) cjk++;
  }
  const latinMatches = text.match(/[A-Za-z0-9_]+/g);
  const latin = latinMatches ? latinMatches.length : 0;
  const words = cjk + latin;
  const minutes = words === 0 ? 0 : Math.max(1, Math.ceil(words / 300));
  return { lines, nonEmpty, chars: text.length, cjk, latin, words, minutes };
}

function parseDelimited(text: string, sep: string, maxRows: number): string[][] {
  const rows: string[][] = [];
  let row: string[] = [];
  let cell = '';
  let inQuotes = false;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (inQuotes) {
      if (ch === '"') {
        if (text[i + 1] === '"') {
          cell += '"';
          i++;
        } else {
          inQuotes = false;
        }
      } else {
        cell += ch;
      }
      continue;
    }
    if (ch === '"' && cell === '') {
      inQuotes = true;
    } else if (ch === sep) {
      row.push(cell);
      cell = '';
    } else if (ch === '\r' || ch === '\n') {
      if (ch === '\r' && text[i + 1] === '\n') i++;
      row.push(cell);
      cell = '';
      if (row.some(c => c !== '')) rows.push(row);
      row = [];
      if (rows.length >= maxRows + 1) break;
    } else {
      cell += ch;
    }
  }
  if (cell !== '' || row.length > 0) {
    row.push(cell);
    if (row.some(c => c !== '')) rows.push(row);
  }
  return rows;
}

function diffLines(aText: string, bText: string) {
  const a = aText.split(/\r?\n/);
  const b = bText.split(/\r?\n/);
  const limit = 400;
  const aSlice = a.slice(0, limit);
  const bSlice = b.slice(0, limit);
  const m = aSlice.length;
  const n = bSlice.length;
  const dp: number[][] = [];
  for (let i = 0; i <= m; i++) {
    dp.push(new Array(n + 1).fill(0));
  }
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      if (aSlice[i] === bSlice[j]) dp[i][j] = dp[i + 1][j + 1] + 1;
      else dp[i][j] = dp[i + 1][j] >= dp[i][j + 1] ? dp[i + 1][j] : dp[i][j + 1];
    }
  }
  const rows: string[][] = [];
  let i = 0;
  let j = 0;
  let added = 0;
  let removed = 0;
  while (i < m && j < n) {
    if (aSlice[i] === bSlice[j]) {
      i++;
      j++;
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      removed++;
      if (rows.length < 200) rows.push(['-', String(i + 1), '', aSlice[i]]);
      i++;
    } else {
      added++;
      if (rows.length < 200) rows.push(['+', '', String(j + 1), bSlice[j]]);
      j++;
    }
  }
  while (i < m) {
    removed++;
    if (rows.length < 200) rows.push(['-', String(i + 1), '', aSlice[i]]);
    i++;
  }
  while (j < n) {
    added++;
    if (rows.length < 200) rows.push(['+', '', String(j + 1), bSlice[j]]);
    j++;
  }
  return { rows, added, removed, truncated: a.length > limit || b.length > limit };
}

export function matches(ctx: Files.Context) {
  if (ctx.items.length === 0 || ctx.items.some(i => i.directory || i.size > MAX_TEXT_BYTES)) {
    return false;
  }
  if (ctx.action === 'structure') {
    return ctx.items.length === 1 && /\.(json|csv|tsv|md|markdown)$/i.test(ctx.items[0].name);
  }
  if (ctx.action === 'diff') {
    return ctx.items.length === 2 && ctx.items.every(i => isTextFile(i.name));
  }
  return ctx.items.every(i => isTextFile(i.name));
}

export function run(ctx: Files.Context) {
  if (ctx.action === 'diff') {
    if (ctx.items.length !== 2) return ctx.ui.message('请同时选择两个文本文件进行对比。', '文本对比');
    const left = ctx.files.text(0);
    const right = ctx.files.text(1);
    const result = diffLines(left, right);
    if (result.added === 0 && result.removed === 0) {
      return ctx.ui.detail({
        title: '文本对比',
        subtitle: ctx.items[0].name + ' ↔ ' + ctx.items[1].name,
        body: result.truncated
          ? '前 400 行内容完全一致（超出 400 行的部分未参与比对）。'
          : '两个文件内容完全一致。',
        metadata: [{ label: '结论', tags: [{ text: '无差异', tone: 'success' }] }],
      });
    }
    const title =
      ctx.items[0].name +
      ' ↔ ' +
      ctx.items[1].name +
      ' (+' +
      result.added +
      ' / -' +
      result.removed +
      (result.truncated ? '，仅比对前 400 行' : '') +
      ')';
    return ctx.ui.table(['变更', '左行号', '右行号', '内容'], result.rows, title);
  }

  if (ctx.action === 'structure') {
    const name = ctx.items[0].name;
    const text = ctx.files.text(0);
    if (/\.json$/i.test(name)) {
      let parsed: unknown;
      try {
        parsed = JSON.parse(text);
      } catch (e) {
        return ctx.ui.detail({
          title: name + ' · JSON 校验',
          body: String(e),
          code: true,
          metadata: [{ label: '状态', tags: [{ text: '语法错误', tone: 'danger' }] }],
        });
      }
      const pretty = JSON.stringify(parsed, null, 2);
      const summary = Array.isArray(parsed)
        ? '数组（' + parsed.length + ' 项）'
        : parsed && typeof parsed === 'object'
          ? '对象（' + Object.keys(parsed as Record<string, unknown>).length + ' 个顶层键）'
          : '标量值';
      const clipped = pretty.length > 32000 ? pretty.slice(0, 32000) + '\n…（已截断）' : pretty;
      return ctx.ui.detail({
        title: name + ' · JSON 格式化',
        body: clipped,
        code: true,
        metadata: [
          { label: '状态', tags: [{ text: '有效 JSON', tone: 'success' }] },
          { label: '结构', value: summary },
        ],
        actions: [{ label: '复制格式化 JSON', copy: clipped }],
      });
    }
    if (/\.(csv|tsv)$/i.test(name)) {
      const sep = /\.tsv$/i.test(name) ? '\t' : ',';
      const rows = parseDelimited(text, sep, 200);
      if (rows.length === 0) return ctx.ui.message('表格文件为空。', name);
      const width = Math.min(20, Math.max(1, rows[0].length));
      const columns = rows[0].slice(0, width).map((h, i) => h.trim() || '列 ' + (i + 1));
      const body = rows.slice(1).map(r => {
        const padded = r.slice(0, width);
        while (padded.length < width) padded.push('');
        return padded;
      });
      return ctx.ui.table(columns, body, name + ' · 表格预览（最多 200 行）');
    }
    const lines = text.split(/\r?\n/);
    const items: Files.ListItem[] = [];
    let inFence = false;
    for (let i = 0; i < lines.length; i++) {
      const trimmed = lines[i].trim();
      if (/^(`{3,}|~{3,})/.test(trimmed)) {
        inFence = !inFence;
        continue;
      }
      if (inFence) continue;
      const m = /^(#{1,6})\s+(.+?)\s*$/.exec(trimmed);
      if (m) {
        const level = m[1].length;
        items.push({
          title: m[2],
          subtitle: '第 ' + (i + 1) + ' 行',
          icon: 'book',
          tags: [{ text: 'H' + level, tone: level <= 2 ? 'accent' : 'neutral' }],
          action: { label: '复制标题', copy: m[2] },
        });
      }
    }
    return ctx.ui.list({
      title: name + ' · Markdown 大纲',
      searchPlaceholder: '搜索标题…',
      empty: { title: '未找到 Markdown 标题' },
      items,
    });
  }

  if (ctx.items.length === 1) {
    const s = countStats(ctx.files.text(0));
    return ctx.ui.grid({
      title: ctx.items[0].name + ' · 文本统计',
      columns: 3,
      items: [
        { title: '总行数', value: String(s.lines), subtitle: '非空行 ' + s.nonEmpty, icon: 'code' },
        { title: '字 / 词数', value: String(s.words), subtitle: '中文 ' + s.cjk + ' · 英文 ' + s.latin, icon: 'book' },
        { title: '阅读耗时', value: s.minutes === 0 ? '0 分钟' : '约 ' + s.minutes + ' 分钟', subtitle: s.chars + ' 字符', icon: 'clock' },
      ],
    });
  }

  const listItems: Files.ListItem[] = [];
  for (let i = 0; i < ctx.items.length; i++) {
    const s = countStats(ctx.files.text(i));
    listItems.push({
      title: ctx.items[i].name,
      subtitle: '总行数 ' + s.lines + '（非空 ' + s.nonEmpty + '） · ' + s.chars + ' 字符',
      icon: 'file',
      tags: [
        { text: s.words + ' 字/词', tone: 'accent' },
        { text: s.minutes === 0 ? '0 分钟' : '约 ' + s.minutes + ' 分钟', tone: 'neutral' },
      ],
    });
  }
  return ctx.ui.list({
    title: '文本统计（' + listItems.length + ' 个文件）',
    searchPlaceholder: '筛选文件…',
    items: listItems,
  });
}
