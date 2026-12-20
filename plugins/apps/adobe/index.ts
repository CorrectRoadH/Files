function isEn(ctx: Files.Context): boolean {
  return (ctx.locale || '').toLowerCase().startsWith('en');
}

function supportsAdobe(ctx: Files.Context): boolean {
  if (!ctx.target || ctx.target.directory) return false;
  if (!/\.(psd|psb|ai|indd)$/i.test(ctx.target.name)) return false;
  const caps = ctx.location?.capabilities || [];
  return caps.includes('localFD');
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB';
  return (bytes / (1024 * 1024)).toFixed(1) + ' MB';
}

function pngNameFor(name: string): string {
  const idx = name.lastIndexOf('.');
  const stem = idx > 0 ? name.slice(0, idx) : name;
  return stem + '.png';
}

function buildMetadata(info: Files.AdobeInfo, size: number, en: boolean): Files.MetaField[] {
  const meta: Files.MetaField[] = [{ label: en ? 'Format' : '格式', value: info.format }];
  if (info.width > 0 && info.height > 0) {
    meta.push({
      label: en ? 'Canvas' : '画布尺寸',
      value: info.width + ' × ' + info.height + (info.format === 'AI' ? ' pt' : ' px'),
    });
  }
  if (info.colorMode) {
    const depth = info.depth ? ' · ' + info.depth + '-bit' : '';
    const ch = info.channels ? ' · ' + info.channels + (en ? ' ch' : ' 通道') : '';
    meta.push({
      label: en ? 'Color' : '色彩模式',
      value: info.colorMode + depth + ch,
    });
  }
  if (info.resolutionDpi && info.resolutionDpi > 0) {
    meta.push({ label: en ? 'Resolution' : '分辨率', value: info.resolutionDpi + ' DPI' });
  }
  if (info.pages && info.pages > 0) {
    meta.push({ label: en ? 'Pages' : '页数', value: String(info.pages) });
  }
  if (info.layers && info.layers.length > 0) {
    meta.push({ label: en ? 'Layers' : '图层数', value: String(info.layers.length) });
  }
  if (info.creator) {
    meta.push({ label: en ? 'Creator' : '创建工具', value: info.creator });
  }
  meta.push({ label: en ? 'File Size' : '文件大小', value: formatSize(size) });
  return meta;
}

export function match(ctx: Files.Context): boolean {
  return supportsAdobe(ctx);
}

export function onThumbnail(ctx: Files.Context): Files.Result | null {
  if (!supportsAdobe(ctx)) return null;
  const img = ctx.files.adobe(0, 'render', 384);
  if (!img?.dataUrl) return null;
  return { thumbnail: img.dataUrl };
}

export function onOpen(ctx: Files.Context): Files.Result {
  const en = isEn(ctx);
  const item = ctx.items[0];
  const info = ctx.files.adobe(0, 'info');
  const layers = info.layers || [];
  const viewMode = (ctx.input || '').trim();

  if (viewMode === 'layers') {
    const items: Files.ListItem[] = layers.map((layer, idx) => {
      const tags: Files.Tag[] = [
        {
          text: layer.visible ? (en ? 'Visible' : '可见') : en ? 'Hidden' : '隐藏',
          tone: layer.visible ? 'success' : 'neutral',
        },
      ];
      if (layer.opacity < 100) {
        tags.push({ text: layer.opacity + '%', tone: 'accent' });
      }
      if (layer.blendMode && layer.blendMode !== 'norm' && layer.blendMode !== 'pass') {
        tags.push({ text: layer.blendMode, tone: 'warning' });
      }
      const dim =
        layer.width > 0 && layer.height > 0 ? layer.width + ' × ' + layer.height + ' px' : '';
      return {
        id: String(idx),
        title: layer.name || (en ? 'Layer ' : '图层 ') + (idx + 1),
        subtitle: dim || (layer.group ? (en ? 'Layer Group' : '图层组') : undefined),
        icon: layer.group ? 'folder' : 'layers',
        tags,
      };
    });
    return ctx.ui.list({
      title: item.name + (en ? ' · Layers' : ' · 图层列表'),
      searchPlaceholder: en ? 'Filter layers by name...' : '按图层名称筛选…',
      empty: {
        title: en ? 'No Layers Found' : '未解析到图层信息',
        description: en
          ? 'This file only contains a flattened image or unsupported layer structure.'
          : '该文件可能仅包含拼合图像，或未保存可读取的图层结构。',
      },
      items,
      actions: [
        {
          label: en ? 'Back to Preview' : '返回画布预览',
          value: 'preview',
          primary: true,
        },
      ],
    });
  }

  let exportToast: { title: string; tone?: Files.ToastTone } | undefined;
  let exported = false;
  if (viewMode === 'export-png') {
    try {
      const hi = ctx.files.adobe(0, 'render', 2400);
      if (hi && hi.dataUrl) {
        const outName = pngNameFor(item.name);
        ctx.files.writeBase64(outName, hi.dataUrl, true);
        exported = true;
        exportToast = {
          title: (en ? 'Exported ' : '已导出 ') + outName,
          tone: 'success',
        };
      } else {
        exportToast = {
          title: en ? 'No renderable composite image found' : '未能提取可导出的拼合图像',
          tone: 'warning',
        };
      }
    } catch (e) {
      exportToast = {
        title: (en ? 'Export failed: ' : '导出失败：') + String(e),
        tone: 'danger',
      };
    }
  }

  const metadata = buildMetadata(info, item.size, en);
  const actions: Files.ActionItem[] = [];
  if (layers.length > 0) {
    actions.push({
      label: (en ? 'Inspect Layers (' : '查看图层 (') + layers.length + ')',
      value: 'layers',
    });
  }

  let rendered: Files.RenderedImage | null = null;
  try {
    rendered = ctx.files.adobe(0, 'render', 1800);
  } catch {
    rendered = null;
  }

  if (rendered && rendered.dataUrl) {
    actions.push({
      label: en ? 'Export PNG' : '导出为 PNG',
      value: 'export-png',
      primary: true,
    });
    const subtitleParts: string[] = [info.format];
    if (info.width > 0 && info.height > 0) {
      subtitleParts.push(info.width + ' × ' + info.height);
    }
    if (info.colorMode) subtitleParts.push(info.colorMode);
    const res = ctx.ui.media({
      title: item.name,
      subtitle: subtitleParts.join(' · '),
      kind: 'image',
      src: rendered.dataUrl,
      metadata,
      actions: actions.length ? actions : undefined,
      toast: exportToast,
    });
    return exported ? { ...res, refresh: true } : res;
  }

  return ctx.ui.detail({
    title: item.name,
    subtitle: info.format,
    body: en
      ? 'No embedded composite preview image was found in this Adobe file. Save with "Maximize Compatibility" (PSD/PSB) or "Create PDF Compatible File" (AI) to enable full canvas preview.'
      : '未能从该 Adobe 文件中提取拼合预览图。建议保存时勾选「最大兼容性」(PSD/PSB) 或「创建 PDF 兼容文件」(AI) 以支持完整画布预览。',
    metadata,
    actions: actions.length ? actions : undefined,
    toast: exportToast,
  });
}

export function onBeforeClose(): Files.Result {
  return { preventClose: false };
}
