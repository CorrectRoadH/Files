type RenameForm = {
  mode?: 'template' | 'replace' | 'case';
  template?: string;
  find?: string;
  replace?: string;
  regex?: boolean;
  start?: string;
  caseMode?: 'lower' | 'upper' | 'kebab' | 'snake';
  apply?: boolean;
};

type PlanEntry = {
  index: number;
  oldName: string;
  newName: string;
  status: 'ok' | 'unchanged' | 'invalid' | 'conflict';
  reason?: string;
};

function isEn(ctx: Files.Context): boolean {
  return (ctx.locale || '').toLowerCase().startsWith('en');
}

function splitName(name: string, directory: boolean): { stem: string; ext: string } {
  if (directory) return { stem: name, ext: '' };
  const idx = name.lastIndexOf('.');
  if (idx <= 0 || idx === name.length - 1) return { stem: name, ext: '' };
  return { stem: name.slice(0, idx), ext: name.slice(idx) };
}

function transformCase(stem: string, mode: string): string {
  switch (mode) {
    case 'lower':
      return stem.toLowerCase();
    case 'upper':
      return stem.toUpperCase();
    case 'kebab':
      return stem
        .trim()
        .replace(/([a-z0-9])([A-Z])/g, '$1-$2')
        .replace(/[\s_]+/g, '-')
        .replace(/-+/g, '-')
        .toLowerCase();
    case 'snake':
      return stem
        .trim()
        .replace(/([a-z0-9])([A-Z])/g, '$1_$2')
        .replace(/[\s-]+/g, '_')
        .replace(/_+/g, '_')
        .toLowerCase();
    default:
      return stem;
  }
}

function applyTemplate(tpl: string, stem: string, ext: string, full: string, num: number): string {
  return tpl.replace(/\{name\}|\{ext\}|\{full\}|\{n(?::(\d+))?\}/g, (token, width) => {
    if (token === '{name}') return stem;
    if (token === '{ext}') return ext;
    if (token === '{full}') return full;
    const pad = Math.min(8, Math.max(1, Number(width || 1)));
    return String(num).padStart(pad, '0');
  });
}

function validSegment(name: string): boolean {
  if (!name || name === '.' || name === '..' || name.length > 255) return false;
  if (name.startsWith('.files-')) return false;
  return !/[\\/\x00-\x1f]/.test(name);
}

function buildPlan(items: Files.Item[], form: RenameForm, en: boolean): { plan: PlanEntry[]; error?: string } {
  const mode = form.mode || 'template';
  const start = Number.isFinite(Number(form.start)) ? Math.floor(Number(form.start)) : 1;
  let re: RegExp | null = null;
  if (mode === 'replace' && form.regex) {
    try {
      re = new RegExp(form.find || '', 'g');
    } catch (e) {
      return {
        plan: [],
        error: (en ? 'Invalid regular expression: ' : '正则表达式无效：') + String(e),
      };
    }
  }

  const raw: PlanEntry[] = items.map((item, idx) => {
    const { stem, ext } = splitName(item.name, item.directory);
    let next = item.name;
    if (mode === 'template') {
      const tpl = (form.template || '{name}_{n:3}{ext}').trim();
      next = applyTemplate(tpl, stem, ext, item.name, start + idx);
    } else if (mode === 'replace') {
      const needle = form.find || '';
      const rep = form.replace ?? '';
      if (needle) {
        if (re) {
          re.lastIndex = 0;
          next = item.name.replace(re, rep);
        } else {
          next = item.name.split(needle).join(rep);
        }
      }
    } else if (mode === 'case') {
      next = transformCase(stem, form.caseMode || 'lower') + ext;
    }

    if (next === item.name) {
      return { index: idx, oldName: item.name, newName: next, status: 'unchanged' };
    }
    if (!validSegment(next)) {
      return {
        index: idx,
        oldName: item.name,
        newName: next,
        status: 'invalid',
        reason: en ? 'Invalid file name' : '文件名非法',
      };
    }
    return { index: idx, oldName: item.name, newName: next, status: 'ok' };
  });

  const seen: Record<string, number> = {};
  for (const row of raw) {
    const key = row.newName.toLowerCase();
    seen[key] = (seen[key] || 0) + 1;
  }
  for (const row of raw) {
    if (row.status === 'ok' && seen[row.newName.toLowerCase()] > 1) {
      row.status = 'conflict';
      row.reason = en ? 'Duplicate target name' : '目标名称重复';
    }
  }
  return { plan: raw };
}

export function matches(ctx: Files.Context): boolean {
  return ctx.items.length >= 1;
}

export function run(ctx: Files.Context): Files.Result {
  const en = isEn(ctx);
  if (!ctx.items.length) {
    return ctx.ui.detail({
      title: en ? 'Batch Rename' : '批量重命名',
      body: en ? 'Select at least one file or folder first.' : '请先选中至少一个文件或文件夹。',
    });
  }

  const rawInput = (ctx.input || '').trim();
  if (!rawInput || rawInput === 'back') {
    return ctx.ui.form({
      title: (en ? 'Batch Rename · ' : '批量重命名 · ') + ctx.items.length + (en ? ' items' : ' 项'),
      description: en
        ? 'Configure a rename rule and preview every change before applying.'
        : '配置规则后先预览每项重命名结果，确认无误后再执行。',
      fields: [
        {
          id: 'mode',
          label: en ? 'Rule Mode' : '重命名模式',
          type: 'select',
          defaultValue: 'template',
          options: [
            { value: 'template', label: en ? 'Template ({name}, {ext}, {n:3})' : '模板命名（{name}、{ext}、{n:3}）' },
            { value: 'replace', label: en ? 'Find & Replace' : '查找与替换' },
            { value: 'case', label: en ? 'Change Case' : '大小写 / 风格转换' },
          ],
        },
        {
          id: 'template',
          label: en ? 'Template (Template mode)' : '命名模板（模板模式生效）',
          type: 'text',
          defaultValue: '{name}_{n:3}{ext}',
          placeholder: '{name}_{n:3}{ext}',
          hint: en
            ? 'Variables: {name} stem, {ext} extension, {full} full name, {n} / {n:3} sequence number'
            : '变量：{name} 原名、{ext} 扩展名、{full} 完整名、{n} / {n:3} 递增序号',
        },
        {
          id: 'start',
          label: en ? 'Start Number' : '起始序号',
          type: 'number',
          defaultValue: '1',
        },
        {
          id: 'find',
          label: en ? 'Find (Replace mode)' : '查找内容（替换模式生效）',
          type: 'text',
          placeholder: en ? 'Text or regex pattern' : '要查找的文字或正则',
        },
        {
          id: 'replace',
          label: en ? 'Replace With' : '替换为',
          type: 'text',
          placeholder: en ? 'Leave empty to remove' : '留空表示删除匹配内容',
        },
        {
          id: 'regex',
          label: en ? 'Use Regular Expression' : '启用正则表达式',
          type: 'checkbox',
        },
        {
          id: 'caseMode',
          label: en ? 'Case Style (Case mode)' : '转换风格（大小写模式生效）',
          type: 'select',
          defaultValue: 'lower',
          options: [
            { value: 'lower', label: en ? 'lowercase' : '全部小写 (lowercase)' },
            { value: 'upper', label: en ? 'UPPERCASE' : '全部大写 (UPPERCASE)' },
            { value: 'kebab', label: en ? 'kebab-case' : '短横线 (kebab-case)' },
            { value: 'snake', label: en ? 'snake_case' : '下划线 (snake_case)' },
          ],
        },
      ],
      submitLabel: en ? 'Preview Changes' : '预览重命名结果',
    });
  }

  let form: RenameForm = {};
  try {
    form = JSON.parse(rawInput) as RenameForm;
  } catch {
    return ctx.ui.detail({
      title: en ? 'Batch Rename' : '批量重命名',
      body: en ? 'Invalid input payload.' : '参数格式无效，请重试。',
    });
  }

  const { plan, error } = buildPlan(ctx.items, form, en);
  if (error) {
    return ctx.ui.detail({
      title: en ? 'Batch Rename · Error' : '批量重命名 · 规则错误',
      body: error,
      actions: [{ label: en ? 'Back to Rules' : '返回修改规则', value: 'back', primary: true }],
    });
  }

  const ready = plan.filter((p) => p.status === 'ok');

  if (form.apply) {
    let renamed = 0;
    const failures: string[] = [];
    for (const row of ready) {
      try {
        ctx.files.rename(row.index, row.newName);
        renamed++;
      } catch (e) {
        failures.push(row.oldName + ' → ' + row.newName + ': ' + String(e));
      }
    }
    const result = ctx.ui.detail({
      title: en ? 'Batch Rename Complete' : '批量重命名完成',
      subtitle:
        (en ? 'Renamed ' : '成功重命名 ') +
        renamed +
        ' / ' +
        ready.length +
        (failures.length ? (en ? ' · Failed ' : ' · 失败 ') + failures.length : ''),
      body: failures.length
        ? failures.join('\n')
        : en
          ? 'All planned items have been renamed safely.'
          : '已安全完成所有计划项的重命名。',
      metadata: [
        { label: en ? 'Selected' : '选中总数', value: String(ctx.items.length) },
        { label: en ? 'Renamed' : '已重命名', value: String(renamed) },
        { label: en ? 'Skipped' : '跳过', value: String(ctx.items.length - ready.length) },
      ],
      toast: {
        title:
          failures.length > 0
            ? (en ? 'Renamed ' : '已重命名 ') + renamed + (en ? ' (with errors)' : ' 项（部分失败）')
            : (en ? 'Renamed ' : '已重命名 ') + renamed + (en ? ' items' : ' 项'),
        tone: failures.length > 0 ? 'warning' : 'success',
      },
    });
    return { ...result, refresh: renamed > 0 };
  }

  const listItems: Files.ListItem[] = plan.map((row) => {
    const tag: Files.Tag =
      row.status === 'ok'
        ? { text: en ? 'Rename' : '将重命名', tone: 'success' }
        : row.status === 'unchanged'
          ? { text: en ? 'Unchanged' : '无变化', tone: 'neutral' }
          : { text: row.reason || (en ? 'Skipped' : '跳过'), tone: 'danger' };
    return {
      id: String(row.index),
      title: row.oldName + '  →  ' + row.newName,
      subtitle: ctx.items[row.index].directory ? (en ? 'Folder' : '文件夹') : (en ? 'File' : '文件'),
      icon: ctx.items[row.index].directory ? 'folder' : 'file',
      tags: [tag],
    };
  });

  const actions: Files.ActionItem[] = [
    { label: en ? 'Edit Rules' : '修改规则', value: 'back' },
  ];
  if (ready.length > 0) {
    actions.push({
      label: (en ? 'Apply Rename (' : '确认重命名 (') + ready.length + ')',
      value: JSON.stringify({ ...form, apply: true }),
      primary: true,
      confirm: en
        ? 'Rename ' + ready.length + ' selected items now?'
        : '确定立即重命名这 ' + ready.length + ' 个项目吗？',
    });
  }

  return ctx.ui.list({
    title:
      (en ? 'Rename Preview · ' : '重命名预览 · ') +
      ready.length +
      (en ? ' to rename' : ' 项待修改'),
    searchPlaceholder: en ? 'Filter preview items...' : '筛选预览项目…',
    empty: { title: en ? 'No items' : '没有项目' },
    items: listItems,
    actions,
  });
}
