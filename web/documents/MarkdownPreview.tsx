import { createMemo, For, Match, Show, Switch, type JSX } from 'solid-js';

type Block =
  | { kind: 'heading'; level: number; text: string }
  | { kind: 'code'; lang: string; text: string }
  | { kind: 'hr' }
  | { kind: 'quote'; lines: string[] }
  | { kind: 'list'; ordered: boolean; items: { text: string; checked?: boolean; line?: number }[] }
  | { kind: 'table'; headers: string[]; rows: string[][] }
  | { kind: 'paragraph'; text: string };

function safeHref(raw: string): string | null {
  const s = raw.trim();
  if (/^(https?:|mailto:)/i.test(s)) return s;
  return null;
}

function renderInline(text: string): JSX.Element[] {
  const out: JSX.Element[] = [];
  const re =
    /`([^`]+)`|\*\*([^*]+)\*\*|__([^_]+)__|~~([^~]+)~~|\*([^*]+)\*|_([^_\s][^_]*?)_|\[([^\]]+)\]\(([^)\s]+)\)/g;
  let last = 0;
  for (const m of text.matchAll(re)) {
    const idx = m.index ?? 0;
    if (idx > last) out.push(text.slice(last, idx));
    if (m[1] !== undefined) {
      out.push(<code class="md-inline-code">{m[1]}</code>);
    } else if (m[2] !== undefined || m[3] !== undefined) {
      out.push(<strong>{renderInline(m[2] ?? m[3])}</strong>);
    } else if (m[4] !== undefined) {
      out.push(<del>{renderInline(m[4])}</del>);
    } else if (m[5] !== undefined || m[6] !== undefined) {
      out.push(<em>{renderInline(m[5] ?? m[6])}</em>);
    } else if (m[7] !== undefined && m[8] !== undefined) {
      const href = safeHref(m[8]);
      if (href) {
        out.push(
          <a href={href} target="_blank" rel="noopener noreferrer">
            {m[7]}
          </a>,
        );
      } else {
        out.push(m[0]);
      }
    }
    last = idx + m[0].length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

function splitTableRow(line: string): string[] {
  const trimmed = line.trim().replace(/^\|/, '').replace(/\|$/, '');
  return trimmed.split('|').map((c) => c.trim());
}

function isTableSep(line: string): boolean {
  const trimmed = line.trim();
  return /^\|?(\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?$/.test(trimmed);
}

function parseMarkdown(source: string): Block[] {
  const lines = source.replace(/\r\n?/g, '\n').split('\n');
  const blocks: Block[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i++;
      continue;
    }

    // Fenced code block
    const fence = line.match(/^(`{3,}|~{3,})\s*([^\s`~]*)\s*$/);
    if (fence) {
      const marker = fence[1][0];
      const len = fence[1].length;
      const lang = fence[2] || '';
      const closeRe = new RegExp(`^${marker}{${len},}\\s*$`);
      const buf: string[] = [];
      i++;
      while (i < lines.length) {
        if (closeRe.test(lines[i])) {
          i++;
          break;
        }
        buf.push(lines[i]);
        i++;
      }
      blocks.push({ kind: 'code', lang, text: buf.join('\n') });
      continue;
    }

    // Horizontal rule
    if (/^\s*(?:[-*_]\s*){3,}$/.test(line)) {
      blocks.push({ kind: 'hr' });
      i++;
      continue;
    }

    // Heading
    const heading = line.match(/^(#{1,6})\s+(.*)$/);
    if (heading) {
      blocks.push({ kind: 'heading', level: heading[1].length, text: heading[2].replace(/\s+#+\s*$/, '') });
      i++;
      continue;
    }

    // Table
    if (line.includes('|') && i + 1 < lines.length && isTableSep(lines[i + 1])) {
      const headers = splitTableRow(line);
      const rows: string[][] = [];
      i += 2;
      while (i < lines.length && lines[i].includes('|') && lines[i].trim()) {
        rows.push(splitTableRow(lines[i]));
        i++;
      }
      blocks.push({ kind: 'table', headers, rows });
      continue;
    }

    // Blockquote
    if (/^\s*>\s?/.test(line)) {
      const q: string[] = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
        q.push(lines[i].replace(/^\s*>\s?/, ''));
        i++;
      }
      blocks.push({ kind: 'quote', lines: q });
      continue;
    }

    // Unordered or ordered list
    const ulMatch = line.match(/^\s*[-*+]\s+(.*)$/);
    const olMatch = line.match(/^\s*\d+\.\s+(.*)$/);
    if (ulMatch || olMatch) {
      const ordered = Boolean(olMatch);
      const itemRe = ordered ? /^\s*\d+\.\s+(.*)$/ : /^\s*[-*+]\s+(.*)$/;
      const items: { text: string; checked?: boolean; line?: number }[] = [];
      while (i < lines.length) {
        const m = lines[i].match(itemRe);
        if (!m) break;
        let itemText = m[1];
        let checked: boolean | undefined;
        let lineNum: number | undefined;
        if (!ordered) {
          const task = itemText.match(/^\[([ xX])\]\s+(.*)$/);
          if (task) {
            checked = task[1].toLowerCase() === 'x';
            itemText = task[2];
            lineNum = i;
          }
        }
        items.push({ text: itemText, checked, line: lineNum });
        i++;
      }
      blocks.push({ kind: 'list', ordered, items });
      continue;
    }

    // Paragraph
    const para: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() &&
      !/^(`{3,}|~{3,})/.test(lines[i]) &&
      !/^(#{1,6})\s+/.test(lines[i]) &&
      !/^\s*>\s?/.test(lines[i]) &&
      !/^\s*(?:[-*_]\s*){3,}$/.test(lines[i]) &&
      !/^\s*(?:[-*+]|\d+\.)\s+/.test(lines[i])
    ) {
      para.push(lines[i]);
      i++;
    }
    blocks.push({ kind: 'paragraph', text: para.join('\n') });
  }
  return blocks;
}

export default function MarkdownPreview(props: {
  text: string;
  onToggleTask?: (lineIndex: number, checked: boolean) => void;
  onRequestEdit?: () => void;
}) {
  const blocks = createMemo(() => parseMarkdown(props.text));
  return (
    <article
      class="md-preview"
      classList={{ editable: !!props.onRequestEdit }}
      title={props.onRequestEdit ? '双击切换到编辑模式' : undefined}
      onDblClick={(e) => {
        if (!props.onRequestEdit) return;
        const t = e.target as HTMLElement | null;
        if (t?.closest('a, input, button')) return;
        props.onRequestEdit();
      }}
    >
      <For
        each={blocks()}
        fallback={
          <div class="md-empty">
            <p>（空文档）</p>
            <Show when={props.onRequestEdit}>
              <button type="button" class="primary" onClick={() => props.onRequestEdit?.()}>
                开始编辑
              </button>
            </Show>
          </div>
        }
      >
        {(b) => (
          <Switch>
            <Match when={b.kind === 'heading' ? b : null}>
              {(h) => {
                const lvl = h().level;
                const body = () => renderInline(h().text);
                if (lvl === 1) return <h1>{body()}</h1>;
                if (lvl === 2) return <h2>{body()}</h2>;
                if (lvl === 3) return <h3>{body()}</h3>;
                if (lvl === 4) return <h4>{body()}</h4>;
                if (lvl === 5) return <h5>{body()}</h5>;
                return <h6>{body()}</h6>;
              }}
            </Match>
            <Match when={b.kind === 'code' ? b : null}>
              {(c) => (
                <pre class="md-code-block" data-lang={c().lang || undefined}>
                  <code>{c().text}</code>
                </pre>
              )}
            </Match>
            <Match when={b.kind === 'hr'}>
              <hr />
            </Match>
            <Match when={b.kind === 'quote' ? b : null}>
              {(q) => (
                <blockquote>
                  <For each={q().lines}>{(l) => <p>{renderInline(l)}</p>}</For>
                </blockquote>
              )}
            </Match>
            <Match when={b.kind === 'list' ? b : null}>
              {(list) => (
                <Show
                  when={list().ordered}
                  fallback={
                    <ul>
                      <For each={list().items}>
                        {(item) => (
                          <li classList={{ 'md-task': item.checked !== undefined }}>
                            <Show when={item.checked !== undefined}>
                              <input
                                type="checkbox"
                                checked={item.checked}
                                disabled={!props.onToggleTask}
                                onChange={(e) => {
                                  if (props.onToggleTask && item.line !== undefined) {
                                    props.onToggleTask(item.line, e.currentTarget.checked);
                                  }
                                }}
                              />
                            </Show>
                            <span>{renderInline(item.text)}</span>
                          </li>
                        )}
                      </For>
                    </ul>
                  }
                >
                  <ol>
                    <For each={list().items}>{(item) => <li>{renderInline(item.text)}</li>}</For>
                  </ol>
                </Show>
              )}
            </Match>
            <Match when={b.kind === 'table' ? b : null}>
              {(tbl) => (
                <div class="md-table-wrap">
                  <table>
                    <thead>
                      <tr>
                        <For each={tbl().headers}>{(h) => <th>{renderInline(h)}</th>}</For>
                      </tr>
                    </thead>
                    <tbody>
                      <For each={tbl().rows}>
                        {(row) => (
                          <tr>
                            <For each={row}>{(cell) => <td>{renderInline(cell)}</td>}</For>
                          </tr>
                        )}
                      </For>
                    </tbody>
                  </table>
                </div>
              )}
            </Match>
            <Match when={b.kind === 'paragraph' ? b : null}>
              {(p) => (
                <p>
                  <For each={p().text.split('\n')}>
                    {(line, idx) => (
                      <>
                        <Show when={idx() > 0}>
                          <br />
                        </Show>
                        {renderInline(line)}
                      </>
                    )}
                  </For>
                </p>
              )}
            </Match>
          </Switch>
        )}
      </For>
    </article>
  );
}
