import { createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import { json, message, type McpSettingsView, type McpToken } from './api';
import { CopyButton, Modal } from './ui';
import './mcp-settings.css';

const lines = (value: string) => value.split('\n').map((line) => line.trim()).filter(Boolean);

export default function McpSettings() {
  const [settings, setSettings] = createSignal<McpSettingsView>();
  const [enabled, setEnabled] = createSignal(false);
  const [allowWrite, setAllowWrite] = createSignal(false);
  const [allowDelete, setAllowDelete] = createSignal(false);
  const [roots, setRoots] = createSignal('');
  const [origins, setOrigins] = createSignal('');
  const [tokens, setTokens] = createSignal<McpToken[]>([]);
  const [secret, setSecret] = createSignal('');
  const [label, setLabel] = createSignal('');
  const [days, setDays] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const life = new AbortController();
  onCleanup(() => life.abort());

  function apply(value: McpSettingsView) {
    setSettings(value);
    setEnabled(value.enabled);
    setAllowWrite(value.allowWrite);
    setAllowDelete(value.allowDelete);
    setRoots(value.allowedRoots.join('\n'));
    setOrigins(value.allowedOrigins.join('\n'));
  }

  async function refreshTokens() {
    setTokens(await json<McpToken[]>('mcp/tokens', {}, life.signal));
  }

  async function run(action: () => Promise<void>) {
    setError('');
    setNotice('');
    setBusy(true);
    try {
      await action();
    } catch (cause) {
      if (!life.signal.aborted) setError(message(cause));
    } finally {
      if (!life.signal.aborted) setBusy(false);
    }
  }

  function load() {
    void run(async () => {
      const [value, currentTokens] = await Promise.all([
        json<McpSettingsView>('mcp/settings', {}, life.signal),
        json<McpToken[]>('mcp/tokens', {}, life.signal),
      ]);
      apply(value);
      setTokens(currentTokens);
    });
  }
  onMount(load);

  const endpoint = createMemo(() => new URL(settings()?.endpoint || '/mcp', window.location.origin).href);
  const examples = createMemo(() => {
    const url = endpoint();
    const config = (header: string) => JSON.stringify({
      mcpServers: { files: { url, headers: { Authorization: header } } },
    }, null, 2);
    return [
      { name: 'Claude Code', text: 'claude mcp add --transport http files "' + url + '" --header "Authorization: Bearer $FILES_MCP_TOKEN"' },
      { name: 'Codex', text: '[mcp_servers.files]\nurl = ' + JSON.stringify(url) + '\nbearer_token_env_var = "FILES_MCP_TOKEN"' },
      { name: 'Cursor', text: config('Bearer ${env:FILES_MCP_TOKEN}') },
      { name: 'Streamable HTTP JSON', text: config('Bearer <MCP_TOKEN>') },
    ];
  });

  return (
    <div class="mcp-settings">
      <Show when={error()}>
        <p class="mcp-error" role="alert">{error()}</p>
      </Show>
      <Show when={notice()}>
        <p role="status">{notice()}</p>
      </Show>
      <Show when={settings()} fallback={
        <Show when={!busy()} fallback={<p role="status">正在加载 MCP 设置…</p>}>
          <button type="button" onClick={load}>重新加载</button>
        </Show>
      }>
        <form onSubmit={(event) => {
          event.preventDefault();
          void run(async () => {
            apply(await json<McpSettingsView>('mcp/save', {
              enabled: enabled(), allowWrite: allowWrite(), allowDelete: allowDelete(),
              allowedRoots: lines(roots()), allowedOrigins: lines(origins()),
            }, life.signal));
            setNotice('MCP 设置已保存');
          });
        }}>
          <fieldset disabled={busy()}>
            <section aria-labelledby="mcp-status">
              <div class="mcp-heading">
                <h2 id="mcp-status">服务状态</h2>
                <span class="mcp-badge" classList={{ enabled: settings()?.enabled }}>
                  {settings()?.enabled ? '已启用' : '已停用'}
                </span>
              </div>
              <label class="mcp-toggle">
                <strong>启用 MCP 服务</strong>
                <input type="checkbox" role="switch" checked={enabled()} onChange={(e) => setEnabled(e.currentTarget.checked)} />
              </label>
              <div class="mcp-row">
                <div>
                  <strong>服务端点</strong>
                  <code>{endpoint()}</code>
                </div>
                <CopyButton value={endpoint()} label="复制端点" />
              </div>
            </section>
            <section aria-labelledby="mcp-permissions">
              <h2 id="mcp-permissions">权限控制</h2>
              <p>{allowWrite() || allowDelete() ? '所有操作仍受令牌账号的目录和权限约束。' : '只读模式。'}</p>
              <label class="mcp-toggle">
                <span><strong>允许写入</strong><small>客户端可创建、覆盖、重命名或移动文件。</small></span>
                <input type="checkbox" role="switch" checked={allowWrite()} onChange={(e) => setAllowWrite(e.currentTarget.checked)} />
              </label>
              <label class="mcp-toggle">
                <span><strong>允许移入回收站</strong><small>客户端可将文件或目录移入账号回收站。</small></span>
                <input type="checkbox" role="switch" checked={allowDelete()} onChange={(e) => setAllowDelete(e.currentTarget.checked)} />
              </label>
              <label class="mcp-field">
                <strong>目录白名单</strong>
                <small>每行一个相对于 Files 根目录的路径。留空时沿用账号权限。</small>
                <textarea rows={3} placeholder="HDD-Storage/Books" value={roots()} onInput={(e) => setRoots(e.currentTarget.value)} />
              </label>
              <label class="mcp-field">
                <strong>允许的 Origin</strong>
                <small>每行一个来源地址，例如 https://agent.example.com。</small>
                <textarea rows={3} value={origins()} onInput={(e) => setOrigins(e.currentTarget.value)} />
              </label>
              <div class="mcp-actions"><button type="submit" class="primary">保存 MCP 设置</button></div>
            </section>
          </fieldset>
        </form>
        <section aria-labelledby="mcp-tokens">
          <h2 id="mcp-tokens">MCP 令牌</h2>
          <p>令牌使用当前账号的权限。明文仅在创建时显示一次。</p>
          <form class="mcp-token-form" onSubmit={(event) => {
            event.preventDefault();
            void run(async () => {
              const created = await json<{ token: string }>('mcp/create-token', {
                label: label(), days: days() === '' ? 0 : Number(days()),
              }, life.signal);
              setLabel('');
              setDays('');
              setSecret(created.token);
              await refreshTokens();
            });
          }}>
            <label class="mcp-field">
              <strong>令牌名称</strong>
              <input required maxLength={120} value={label()} onInput={(e) => setLabel(e.currentTarget.value)} />
            </label>
            <label class="mcp-field">
              <strong>有效天数</strong>
              <input type="number" min="1" max="3650" step="1" placeholder="留空表示长期有效" value={days()} onInput={(e) => setDays(e.currentTarget.value)} />
            </label>
            <button type="submit" class="primary" disabled={busy()}>创建令牌</button>
          </form>
          <Show when={tokens().length} fallback={<p>暂无 MCP 令牌。</p>}>
            <ul class="mcp-tokens">
              <For each={tokens()}>{(token) =>
                <li class="mcp-row">
                  <div>
                    <strong>{token.label}</strong>
                    <small>{token.expires === 0 ? '长期有效' :
                      (token.expires * 1000 <= Date.now() ? '已过期 · ' : '到期 · ') +
                      new Date(token.expires * 1000).toLocaleString()}</small>
                  </div>
                  <button type="button" disabled={busy()} aria-label={'撤销 ' + token.label} onClick={() => {
                    void run(async () => {
                      await json('mcp/revoke-token', { id: token.id }, life.signal);
                      setTokens((current) => current.filter((item) => item.id !== token.id));
                      setNotice('令牌已撤销');
                    });
                  }}>撤销</button>
                </li>
              }</For>
            </ul>
          </Show>
        </section>
        <section aria-labelledby="mcp-connect">
          <h2 id="mcp-connect">客户端快速接入</h2>
          <p>将令牌存入客户端进程的 <code>FILES_MCP_TOKEN</code> 环境变量，或在通用配置中替换占位符。</p>
          <For each={examples()}>{(example) => (
            <div class="mcp-example">
              <div class="mcp-row">
                <h3>{example.name}</h3>
                <CopyButton value={example.text} label={'复制 ' + example.name + ' 配置'} />
              </div>
              <pre><code>{example.text}</code></pre>
            </div>
          )}</For>
        </section>
        <Show when={secret()}>
          <Modal title="MCP 令牌已创建" onClose={() => setSecret('')} class="mcp-secret">
            <p>请在关闭窗口前复制令牌。</p>
            <input aria-label="MCP 令牌明文" readOnly value={secret()} onFocus={(e) => e.currentTarget.select()} />
            <div class="mcp-actions"><CopyButton value={secret()} label="复制令牌" /></div>
          </Modal>
        </Show>
      </Show>
    </div>
  );
}
