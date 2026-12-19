import { createSignal, onMount, For, Index, Show } from 'solid-js';
import { json } from '../api';

type Rule = { path: string[]; deny: string[] };
type Group = { name: string; rules: Rule[] };
type Account = {
  user: string;
  admin: boolean;
  disabled: boolean;
  subject: string;
  issuer: string;
  root: string[];
  grants: string[];
  groups: string[];
  rules: Rule[];
};
type Data = {
  users: Account[];
  groups: Group[];
  issuer: string;
  events: { user: string; action: string; created: number }[];
  totpUsers?: string[];
};
const labels: Record<string, string> = {
  read: '读取',
  download: '下载',
  write: '写入',
  delete: '删除',
};
const blank = (): Account => ({
  user: '',
  admin: false,
  disabled: false,
  root: [],
  grants: ['read'],
  groups: [],
  rules: [],
  issuer: '',
  subject: '',
});
function segments(v: string) {
  return v
    .split('/')
    .map((s) => s.trim())
    .filter(Boolean);
}
function Checks(p: {
  options: string[];
  value: string[];
  onChange: (v: string[]) => void;
  actions?: boolean;
}) {
  return (
    <div class="id-row">
      <For each={p.options}>
        {(k) => (
          <label>
            <input
              type="checkbox"
              checked={p.value?.includes(k) ?? false}
              onChange={(e) =>
                p.onChange(
                  e.currentTarget.checked
                    ? [...(p.value ?? []), k]
                    : p.value.filter((v) => v !== k),
                )
              }
            />
            {p.actions ? labels[k] : k}
          </label>
        )}
      </For>
    </div>
  );
}
function Rules(p: { value: Rule[]; onChange: (rules: Rule[]) => void }) {
  function update(i: number, d: Partial<Rule>) {
    p.onChange(p.value.map((r, n) => (n === i ? { ...r, ...d } : r)));
  }
  return (
    <div class="id-card">
      <strong>按路径拒绝权限</strong>
      <p>路径相对用户根目录，留空匹配全部。拒绝规则也适用于子目录。</p>
      <Index each={p.value}>
        {(r, i) => (
          <div>
            <input
              aria-label="拒绝路径"
              placeholder="例如 项目/归档"
              value={r().path?.join('/') ?? ''}
              onInput={(e) => update(i, { path: segments(e.currentTarget.value) })}
            />
            <Checks
              actions
              options={Object.keys(labels)}
              value={r().deny}
              onChange={(deny) => update(i, { deny })}
            />
            <button type="button" onClick={() => p.onChange(p.value.filter((_, n) => n !== i))}>
              移除规则
            </button>
          </div>
        )}
      </Index>
      <button
        type="button"
        onClick={() => p.onChange([...(p.value ?? []), { path: [], deny: ['write', 'delete'] }])}
      >
        添加限制
      </button>
    </div>
  );
}
export default function Admin(props: { user: string; logout: () => void }) {
  const [data, setData] = createSignal<Data>();
  const [account, setAccount] = createSignal(blank());
  const [editing, setEditing] = createSignal(false);
  const [group, setGroup] = createSignal<Group>({ name: '', rules: [] });
  const [editingGroup, setEditingGroup] = createSignal(false);
  const [msg, setMsg] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  function update(v: Partial<Account>) {
    setAccount({ ...account(), ...v });
  }
  async function run(op = 'list', payload: unknown = {}, targetUser = '') {
    if (busy()) return false;
    setBusy(true);
    setMsg('');
    let ok = false;
    try {
      if (op !== 'list') {
        await json('admin/' + op, payload);
        ok = true;
        if (
          (op === 'update' && account().user === props.user) ||
          ((op === 'reset-password' || op === 'reset-totp') && targetUser === props.user)
        ) {
          props.logout();
          return true;
        }
        setMsg(
          op === 'reset-password'
            ? '已重置密码并注销该账号会话'
            : op === 'reset-totp'
              ? '已清除双重验证并注销该账号会话'
              : '已保存',
        );
        if (op.endsWith('group')) {
          setEditingGroup(false);
          setGroup({ name: '', rules: [] });
        } else if (op === 'create' || op === 'update') {
          setEditing(false);
          setAccount(blank());
        }
      }
      setData(await json<Data>('admin/list'));
      return ok || op === 'list';
    } catch (e) {
      setMsg((e as Error).message);
      return false;
    } finally {
      setBusy(false);
    }
  }
  onMount(() => void run());
  return (
    <>
      <Show when={msg()}>
        <p role="status">{msg()}</p>
      </Show>
      <Show when={data()}>
        {(info) => (
          <fieldset disabled={busy()}>
            <p>修改用户或组会注销受影响的会话并撤销其令牌。</p>
            <form
              class="id-card"
              onSubmit={(e) => {
                e.preventDefault();
                const f = e.currentTarget;
                const a = account();
                const payload = a.admin ? { ...a, root: [], rules: [], groups: [], grants: [] } : a;
                void run(editing() ? 'update' : 'create', {
                  account: payload,
                  password: new FormData(f).get('password') ?? '',
                }).then((ok) => {
                  if (ok) {
                    const password = f.elements.namedItem('password') as HTMLInputElement | null;
                    if (password) password.value = '';
                  }
                });
              }}
            >
              <h3>账号权限</h3>
              <select
                aria-label="选择用户"
                value={editing() ? account().user : ''}
                onChange={(e) => {
                  const a = info().users.find((v) => v.user === e.currentTarget.value);
                  setEditing(!!a);
                  setAccount(a ?? blank());
                }}
              >
                <option value="">新建账号</option>
                <For each={info().users}>
                  {(a) => (
                    <option value={a.user}>
                      {a.user}
                      {a.disabled ? ' · 已停用' : a.admin ? ' · 管理员' : ''}
                    </option>
                  )}
                </For>
              </select>
              <Show when={!editing()}>
                <label>
                  账号
                  <input
                    required
                    value={account().user}
                    onInput={(e) => update({ user: e.currentTarget.value })}
                  />
                </label>
                <label>
                  初始密码（12–72 字节）
                  <input type="password" name="password" required autocomplete="new-password" />
                </label>
              </Show>
              <div class="id-row">
                <label>
                  <input
                    type="checkbox"
                    checked={account().admin}
                    onChange={(e) => update({ admin: e.currentTarget.checked })}
                  />
                  管理员（全部权限）
                </label>
                <label>
                  <input
                    type="checkbox"
                    checked={account().disabled}
                    onChange={(e) => update({ disabled: e.currentTarget.checked })}
                  />
                  停用
                </label>
              </div>
              <Show when={!account().admin}>
                <label>
                  已有根目录
                  <input
                    required
                    placeholder="例如 成员/小林"
                    value={account().root?.join('/') ?? ''}
                    onInput={(e) => update({ root: segments(e.currentTarget.value) })}
                  />
                </label>
                <strong>允许权限</strong>
                <Checks
                  actions
                  options={Object.keys(labels)}
                  value={account().grants}
                  onChange={(grants) => update({ grants })}
                />
                <Show when={info().groups.length}>
                  <strong>所属组</strong>
                  <Checks
                    options={info().groups.map((g) => g.name)}
                    value={account().groups}
                    onChange={(groups) => update({ groups })}
                  />
                </Show>
                <Rules value={account().rules} onChange={(rules) => update({ rules })} />
              </Show>
              <Show when={info().issuer || account().subject}>
                <label>
                  OIDC 主体标识（sub） · {info().issuer}
                  <input
                    value={account().subject}
                    onInput={(e) =>
                      update({ issuer: info().issuer, subject: e.currentTarget.value })
                    }
                  />
                </label>
              </Show>
              <button class="primary">{editing() ? '保存权限' : '创建账号'}</button>
            </form>
            <Show when={editing()}>
              <form
                class="id-card"
                onSubmit={(e) => {
                  e.preventDefault();
                  const f = e.currentTarget;
                  const target = account().user;
                  const nextPassword = String(new FormData(f).get('resetPassword') ?? '');
                  if (!nextPassword) return;
                  if (
                    !confirm(
                      `确定重置账号「${target}」的密码吗？该账号的所有会话和 API 令牌都会被撤销。`,
                    )
                  )
                    return;
                  void run('reset-password', { user: target, password: nextPassword }, target).then(
                    (ok) => {
                      if (ok) f.reset();
                    },
                  );
                }}
              >
                <h3>密码与双重验证恢复 · {account().user}</h3>
                <label>
                  重置密码（12–72 字节）
                  <input
                    required
                    type="password"
                    name="resetPassword"
                    autocomplete="new-password"
                    placeholder="输入新密码（12–72 字节）"
                  />
                </label>
                <div class="id-row">
                  <button class="primary">重置密码</button>
                  <Show when={info().totpUsers?.includes(account().user)}>
                    <button
                      type="button"
                      onClick={() => {
                        const target = account().user;
                        if (
                          confirm(
                            `确定清除账号「${target}」的双重验证与恢复码吗？该账号需要重新登录。`,
                          )
                        )
                          void run('reset-totp', { user: target }, target);
                      }}
                    >
                      清除双重验证
                    </button>
                  </Show>
                </div>
              </form>
            </Show>
            <form
              class="id-card"
              onSubmit={(e) => {
                e.preventDefault();
                if (!editingGroup() && info().groups.some((g) => g.name === group().name)) {
                  setMsg('已有同名组，请从列表选择后编辑');
                  return;
                }
                void run('group', { group: group() });
              }}
            >
              <h3>用户组</h3>
              <select
                aria-label="选择用户组"
                value={editingGroup() ? group().name : ''}
                onChange={(e) => {
                  setEditingGroup(!!e.currentTarget.value);
                  setGroup(
                    info().groups.find((g) => g.name === e.currentTarget.value) ?? {
                      name: '',
                      rules: [],
                    },
                  );
                }}
              >
                <option value="">新建组</option>
                <For each={info().groups}>{(g) => <option value={g.name}>{g.name}</option>}</For>
              </select>
              <label>
                组名
                <input
                  required
                  readonly={editingGroup()}
                  value={group().name}
                  onInput={(e) => setGroup({ ...group(), name: e.currentTarget.value })}
                />
              </label>
              <Rules value={group().rules} onChange={(rules) => setGroup({ ...group(), rules })} />
              <button class="primary">保存组</button>
              <Show when={editingGroup()}>
                <button type="button" onClick={() => run('remove-group', { group: group() })}>
                  删除空组
                </button>
              </Show>
            </form>
            <div class="id-card">
              <h3>最近 200 条活动</h3>
              <button onClick={() => run()}>刷新</button>
              <For each={info().events}>
                {(v) => (
                  <div class="id-row">
                    <span>
                      {new Date(v.created * 1000).toLocaleString()} · {v.user}
                    </span>
                    <span>{v.action}</span>
                  </div>
                )}
              </For>
            </div>
          </fieldset>
        )}
      </Show>
    </>
  );
}
