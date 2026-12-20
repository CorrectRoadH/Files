import { createSignal, For, onCleanup, Show } from 'solid-js';
import { ArrowUp, FileKey2, Folder, KeyRound, Plus, Shield, Trash2, Upload, X } from 'lucide-solid';
import { json, message, type Connection, type Entry, type Provider, type Session } from './api';
import type { Remote } from './PluginSettings';
import { Modal } from './ui';

type UploadedKeyfile = { name: string; data: string };

const HASH_OPTIONS = [
  { value: '', label: '自动检测（推荐）' },
  { value: 'sha512', label: 'SHA-512' },
  { value: 'sha256', label: 'SHA-256' },
  { value: 'blake2s', label: 'BLAKE2s-256' },
  { value: 'ripemd160', label: 'RIPEMD-160' },
];

const CREATE_HASH_OPTIONS = [
  { value: 'sha512', label: 'SHA-512（默认）' },
  { value: 'sha256', label: 'SHA-256' },
  { value: 'blake2s', label: 'BLAKE2s-256' },
  { value: 'ripemd160', label: 'RIPEMD-160' },
];

const CIPHER_OPTIONS = [
  { value: 'aes', label: 'AES-256-XTS（默认，最快）' },
  { value: 'serpent', label: 'Serpent-256-XTS' },
  { value: 'twofish', label: 'Twofish-256-XTS' },
  { value: 'aes-twofish', label: 'AES(Twofish)' },
  { value: 'serpent-aes', label: 'Serpent(AES)' },
  { value: 'twofish-serpent', label: 'Twofish(Serpent)' },
  { value: 'aes-twofish-serpent', label: 'AES(Twofish(Serpent))' },
  { value: 'serpent-twofish-aes', label: 'Serpent(Twofish(AES))' },
];

const MAX_KEYFILE_BYTES = 1 << 20; // VeraCrypt reads at most the first 1 MiB of each keyfile.

function parseStoredKeyfiles(raw?: string): string[] {
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw);
    if (Array.isArray(parsed)) {
      return parsed.filter((s): s is string => typeof s === 'string' && s.trim().length > 0);
    }
  } catch {
    /* ignore */
  }
  return [];
}

async function readKeyfileBase64(file: File): Promise<string> {
  const slice = file.slice(0, MAX_KEYFILE_BYTES);
  const buf = new Uint8Array(await slice.arrayBuffer());
  let binary = '';
  const chunk = 0x8000;
  for (let i = 0; i < buf.length; i += chunk) {
    binary += String.fromCharCode(...buf.subarray(i, i + chunk));
  }
  return btoa(binary);
}

function LocalFilePicker(props: {
  title: string;
  onSelect: (relPath: string) => void;
  onCancel: () => void;
}) {
  const [dir, setDir] = createSignal<string[]>([]);
  const [rows, setRows] = createSignal<Entry[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const ctrl = new AbortController();
  onCleanup(() => ctrl.abort());

  async function load(next: string[]) {
    setBusy(true);
    setError('');
    try {
      const list = await json<Entry[]>('providers/local/list', { path: next }, ctrl.signal);
      if (ctrl.signal.aborted) return;
      setDir(next);
      setRows(
        list
          .filter((e) => !e.name.startsWith('.files-'))
          .sort(
            (a, b) =>
              Number(b.directory) - Number(a.directory) ||
              a.name.localeCompare(b.name, 'zh-CN', { numeric: true }),
          ),
      );
    } catch (e) {
      if (!ctrl.signal.aborted) setError(message(e));
    } finally {
      if (!ctrl.signal.aborted) setBusy(false);
    }
  }
  void load([]);

  return (
    <div class="vault-picker">
      <div class="vault-picker-head">
        <strong>{props.title}</strong>
        <button type="button" class="vault-picker-close" onClick={props.onCancel}>
          <X />
        </button>
      </div>
      <nav class="vault-picker-nav">
        <button
          type="button"
          disabled={busy() || !dir().length}
          onClick={() => void load(dir().slice(0, -1))}
        >
          <ArrowUp />
        </button>
        <button type="button" disabled={busy()} onClick={() => void load([])}>
          本地文件
        </button>
        <For each={dir()}>
          {(seg, i) => (
            <button type="button" disabled={busy()} onClick={() => void load(dir().slice(0, i() + 1))}>
              / {seg}
            </button>
          )}
        </For>
      </nav>
      <Show when={error()}>
        <p role="alert">{error()}</p>
      </Show>
      <div class="folder-picker vault-picker-list">
        <For each={rows()} fallback={<small>{busy() ? '加载中…' : '当前目录为空'}</small>}>
          {(item) => (
            <button
              type="button"
              disabled={busy()}
              onClick={() => {
                const full = [...dir(), item.name];
                if (item.directory) void load(full);
                else props.onSelect(full.join('/'));
              }}
            >
              <Show when={item.directory} fallback={<FileKey2 />}>
                <Folder class="folder" />
              </Show>
              <span>{item.name}</span>
            </button>
          )}
        </For>
      </div>
    </div>
  );
}

function KeyfileSection(props: {
  localKeys: string[];
  uploadedKeys: UploadedKeyfile[];
  onAddLocal: (relPath: string) => void;
  onRemoveLocal: (relPath: string) => void;
  onAddUploaded: (files: UploadedKeyfile[]) => void;
  onRemoveUploaded: (index: number) => void;
  onError: (msg: string) => void;
}) {
  const [picking, setPicking] = createSignal(false);
  let fileInput!: HTMLInputElement;

  async function handleUpload(list: FileList | null) {
    if (!list || !list.length) return;
    try {
      const added: UploadedKeyfile[] = [];
      for (const f of Array.from(list).slice(0, 8)) {
        const data = await readKeyfileBase64(f);
        added.push({ name: f.name, data });
      }
      props.onAddUploaded(added);
    } catch (e) {
      props.onError('读取密钥文件失败：' + message(e));
    }
  }

  return (
    <div class="vault-keyfiles">
      <div class="vault-kf-head">
        <span>
          <KeyRound /> 密钥文件（Keyfiles，可选）
        </span>
        <div class="vault-kf-btns">
          <button type="button" class="secondary" onClick={() => setPicking((v) => !v)}>
            <Plus />
            选择本地文件
          </button>
          <button type="button" class="secondary" onClick={() => fileInput.click()}>
            <Upload />
            上传临时密钥
          </button>
          <input
            ref={fileInput}
            type="file"
            multiple
            style={{ display: 'none' }}
            onChange={(e) => {
              void handleUpload(e.currentTarget.files);
              e.currentTarget.value = '';
            }}
          />
        </div>
      </div>
      <Show when={props.localKeys.length > 0 || props.uploadedKeys.length > 0}>
        <div class="vault-kf-chips">
          <For each={props.localKeys}>
            {(kf) => (
              <span class="vault-kf-chip" title={'本地文件：/' + kf}>
                <FileKey2 />
                <span>/{kf}</span>
                <button
                  type="button"
                  aria-label={'移除 ' + kf}
                  onClick={() => props.onRemoveLocal(kf)}
                >
                  <X />
                </button>
              </span>
            )}
          </For>
          <For each={props.uploadedKeys}>
            {(kf, idx) => (
              <span class="vault-kf-chip is-upload" title="仅本次传输，不写入服务器磁盘">
                <Upload />
                <span>{kf.name}（临时）</span>
                <button
                  type="button"
                  aria-label={'移除 ' + kf.name}
                  onClick={() => props.onRemoveUploaded(idx())}
                >
                  <X />
                </button>
              </span>
            )}
          </For>
        </div>
      </Show>
      <Show when={picking()}>
        <LocalFilePicker
          title="选择本地密钥文件"
          onSelect={(rel) => {
            props.onAddLocal(rel);
            setPicking(false);
          }}
          onCancel={() => setPicking(false)}
        />
      </Show>
    </div>
  );
}

export function VaultMountModal(props: {
  provider: Provider;
  session: Session;
  existing?: Connection;
  initialPath?: string;
  initialLabel?: string;
  initialError?: string;
  onClose: () => void;
  onUpdateSession: (s: Session) => void;
  onConnected: (remote: Remote, entries: Entry[]) => void;
  onForget?: (provider: Provider, loc: Connection) => Promise<void>;
}) {
  const existingProfile = props.existing?.profile || {};
  const [vaultPath, setVaultPath] = createSignal(existingProfile.path || props.initialPath || '');
  const [pickingVault, setPickingVault] = createSignal(!vaultPath());
  const [pw, setPw] = createSignal('');
  const [pim, setPim] = createSignal(existingProfile.pim || '');
  const [hash, setHash] = createSignal(existingProfile.hash || '');
  const [hidden, setHidden] = createSignal(existingProfile.hidden === 'true');
  const [readOnly, setReadOnly] = createSignal(existingProfile.readOnly === 'true');
  const [localKeys, setLocalKeys] = createSignal<string[]>(
    parseStoredKeyfiles(existingProfile.keyfiles),
  );
  const [uploadedKeys, setUploadedKeys] = createSignal<UploadedKeyfile[]>([]);
  const [showAdv, setShowAdv] = createSignal(
    Boolean(
      existingProfile.pim ||
        existingProfile.hash ||
        existingProfile.hidden === 'true' ||
        existingProfile.readOnly === 'true',
    ),
  );
  const [submitting, setSubmitting] = createSignal(false);
  const [problem, setProblem] = createSignal(props.initialError || '');

  const titleLabel = () =>
    props.existing?.label ||
    props.initialLabel ||
    vaultPath().split('/').pop() ||
    '加密卷';

  const hasAuth = () =>
    pw().length > 0 || localKeys().length > 0 || uploadedKeys().length > 0;

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    const cleanPath = vaultPath().trim().replace(/^\/+|\/+$/g, '');
    if (!cleanPath) {
      setProblem('请选择要挂载的加密卷文件');
      return;
    }
    if (!hasAuth()) {
      setProblem('请输入卷密码，或至少选择一个密钥文件');
      return;
    }
    const cleanPim = pim().trim();
    if (cleanPim) {
      const n = Number(cleanPim);
      if (!Number.isInteger(n) || n < 1 || n > 10000) {
        setProblem('PIM 需为 1 到 10000 之间的整数');
        return;
      }
    }
    setSubmitting(true);
    setProblem('');
    try {
      const profile: Record<string, string> = {
        path: cleanPath,
        pim: cleanPim,
        hash: hash(),
        hidden: hidden() ? 'true' : 'false',
        readOnly: readOnly() ? 'true' : 'false',
        keyfiles: localKeys().length ? JSON.stringify(localKeys()) : '',
      };
      const baseName = cleanPath.split('/').pop() || '加密卷';
      const res = await json<{ location: Connection; entries: Entry[] }>(
        'providers/veracrypt/connect',
        {
          id: props.existing?.id,
          label: props.existing?.label || baseName.replace(/\.(hc|tc|vc)$/i, ''),
          profile,
          revision: props.provider.revision,
          secrets: pw() ? { password: pw() } : {},
          keyfileData: uploadedKeys().map((k) => k.data),
          remember: props.session.canRemember && uploadedKeys().length === 0,
        },
      );
      const nextSession = await json<Session>('session', {});
      props.onUpdateSession(nextSession);
      const updatedProvider =
        nextSession.providers.find((x) => x.id === 'veracrypt') || props.provider;
      props.onClose();
      props.onConnected(
        {
          provider: updatedProvider,
          location: res.location,
          secrets: res.location.savedSecret ? {} : pw() ? { password: pw() } : {},
        },
        res.entries,
      );
    } catch (err) {
      setProblem(message(err));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Modal title={'挂载加密卷 · ' + titleLabel()} onClose={props.onClose} class="vault-modal">
      <form
        class="stack"
        autocomplete="off"
        data-1p-ignore="true"
        data-lpignore="true"
        data-bwignore="true"
        onSubmit={(e) => void submit(e)}
      >
        <div class="vault-path-row">
          <span>
            <Shield /> 卷文件：<code>/{vaultPath() || '未选择'}</code>
          </span>
          <Show when={!props.existing}>
            <button
              type="button"
              class="secondary"
              onClick={() => setPickingVault((v) => !v)}
            >
              {pickingVault() ? '收起' : '更换文件'}
            </button>
          </Show>
        </div>
        <Show when={pickingVault() && !props.existing}>
          <LocalFilePicker
            title="选择 VeraCrypt 加密卷文件"
            onSelect={(rel) => {
              setVaultPath(rel);
              setPickingVault(false);
            }}
            onCancel={() => setPickingVault(false)}
          />
        </Show>

        <label>
          卷密码（如仅用密钥文件可留空）
          <input
            type="password"
            name="vc_pass"
            autofocus
            autocomplete="off"
            data-1p-ignore="true"
            data-lpignore="true"
            data-bwignore="true"
            placeholder="输入 VeraCrypt 卷密码"
            value={pw()}
            onInput={(e) => setPw(e.currentTarget.value)}
          />
        </label>

        <KeyfileSection
          localKeys={localKeys()}
          uploadedKeys={uploadedKeys()}
          onAddLocal={(rel) => {
            if (!localKeys().includes(rel)) setLocalKeys((prev) => [...prev, rel]);
          }}
          onRemoveLocal={(rel) => setLocalKeys((prev) => prev.filter((x) => x !== rel))}
          onAddUploaded={(added) => setUploadedKeys((prev) => [...prev, ...added].slice(0, 8))}
          onRemoveUploaded={(idx) =>
            setUploadedKeys((prev) => prev.filter((_, i) => i !== idx))
          }
          onError={setProblem}
        />

        <div class="vault-adv-toggle">
          <button
            type="button"
            class="secondary"
            onClick={() => setShowAdv((v) => !v)}
          >
            {showAdv() ? '收起高级选项（PIM / 哈希 / 隐藏卷 / 只读）' : '展开高级选项（PIM / 哈希 / 隐藏卷 / 只读）'}
          </button>
        </div>

        <Show when={showAdv()}>
          <div class="vault-adv-grid">
            <label>
              PIM（留空使用默认迭代次数）
              <input
                type="number"
                min="1"
                max="10000"
                step="1"
                name="vc_pim"
                autocomplete="off"
                placeholder="例如 485（可选）"
                value={pim()}
                onInput={(e) => setPim(e.currentTarget.value)}
              />
            </label>
            <label>
              哈希算法（PRF）
              <select value={hash()} onChange={(e) => setHash(e.currentTarget.value)}>
                <For each={HASH_OPTIONS}>
                  {(opt) => <option value={opt.value}>{opt.label}</option>}
                </For>
              </select>
            </label>
            <label class="vault-check-row">
              <input
                type="checkbox"
                checked={hidden()}
                onChange={(e) => setHidden(e.currentTarget.checked)}
              />
              <span>优先解锁隐藏卷（Hidden Volume）</span>
            </label>
            <label class="vault-check-row">
              <input
                type="checkbox"
                checked={readOnly()}
                onChange={(e) => setReadOnly(e.currentTarget.checked)}
              />
              <span>以只读模式挂载</span>
            </label>
          </div>
        </Show>

        <small>
          支持 AES / Serpent / Twofish 及其级联算法、SHA-512 / SHA-256 / BLAKE2s / RIPEMD-160、自定义 PIM 与多密钥文件。
        </small>

        <Show when={problem()}>
          <p role="alert">{problem()}</p>
        </Show>

        <div class="actions">
          <Show when={props.existing && props.onForget}>
            <button
              type="button"
              class="subtle-danger"
              disabled={submitting()}
              onClick={() => void props.onForget?.(props.provider, props.existing!)}
            >
              <Trash2 />
              从侧栏移除
            </button>
          </Show>
          <button type="button" onClick={props.onClose}>
            取消
          </button>
          <button class="primary" disabled={submitting() || !hasAuth()}>
            {submitting() ? '正在解锁挂载…' : '挂载并打开'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

export function VaultCreateModal(props: {
  provider: Provider;
  session: Session;
  directory: string[];
  onClose: () => void;
  onUpdateSession: (s: Session) => void;
  onConnected: (remote: Remote, entries: Entry[]) => void;
}) {
  const [vName, setVName] = createSignal('vault.hc');
  const [vSize, setVSize] = createSignal('64');
  const [vLabel, setVLabel] = createSignal('');
  const [vPass, setVPass] = createSignal('');
  const [vPass2, setVPass2] = createSignal('');
  const [pim, setPim] = createSignal('');
  const [cipher, setCipher] = createSignal('aes');
  const [hash, setHash] = createSignal('sha512');
  const [localKeys, setLocalKeys] = createSignal<string[]>([]);
  const [uploadedKeys, setUploadedKeys] = createSignal<UploadedKeyfile[]>([]);
  const [submitting, setSubmitting] = createSignal(false);
  const [problem, setProblem] = createSignal('');

  const hasAuth = () =>
    vPass().length > 0 || localKeys().length > 0 || uploadedKeys().length > 0;

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    const clean = vName().trim();
    if (!clean) {
      setProblem('请输入文件名');
      return;
    }
    if (!hasAuth()) {
      setProblem('请设置卷密码，或至少选择一个密钥文件');
      return;
    }
    if (vPass() !== vPass2()) {
      setProblem('两次输入的密码不一致');
      return;
    }
    const cleanPim = pim().trim();
    let pimNum = 0;
    if (cleanPim) {
      pimNum = Number(cleanPim);
      if (!Number.isInteger(pimNum) || pimNum < 1 || pimNum > 10000) {
        setProblem('PIM 需为 1 到 10000 之间的整数');
        return;
      }
    }
    setSubmitting(true);
    setProblem('');
    try {
      const res = await json<{ location: Connection; entries: Entry[] }>(
        'providers/veracrypt/create',
        {
          revision: props.provider.revision,
          path: [...props.directory, clean],
          size: Number(vSize()) * 1024 * 1024,
          label: vLabel().trim() || clean.replace(/\.(hc|tc|vc)$/i, ''),
          cipher: cipher(),
          hash: hash(),
          pim: pimNum,
          profile: {
            pim: cleanPim,
            hash: hash(),
            keyfiles: localKeys().length ? JSON.stringify(localKeys()) : '',
          },
          secrets: vPass() ? { password: vPass() } : {},
          keyfileData: uploadedKeys().map((k) => k.data),
          remember: props.session.canRemember && uploadedKeys().length === 0,
        },
      );
      const nextSession = await json<Session>('session', {});
      props.onUpdateSession(nextSession);
      const updatedProvider =
        nextSession.providers.find((x) => x.id === 'veracrypt') || props.provider;
      props.onClose();
      props.onConnected(
        {
          provider: updatedProvider,
          location: res.location,
          secrets: res.location.savedSecret ? {} : vPass() ? { password: vPass() } : {},
        },
        res.entries,
      );
    } catch (err) {
      setProblem(message(err));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Modal title="新建 VeraCrypt 加密卷" onClose={props.onClose} class="vault-modal">
      <form
        class="stack"
        autocomplete="off"
        data-1p-ignore="true"
        data-lpignore="true"
        data-bwignore="true"
        onSubmit={(e) => void submit(e)}
      >
        <p>将创建在：/{props.directory.join('/') || '根目录'}</p>
        <div class="vault-adv-grid">
          <label>
            文件名
            <input
              name="vc_file"
              required
              autocomplete="off"
              data-1p-ignore="true"
              data-lpignore="true"
              data-bwignore="true"
              value={vName()}
              onInput={(e) => setVName(e.currentTarget.value)}
            />
          </label>
          <label>
            容量大小
            <select value={vSize()} onChange={(e) => setVSize(e.currentTarget.value)}>
              <option value="16">16 MiB</option>
              <option value="64">64 MiB</option>
              <option value="256">256 MiB</option>
              <option value="1024">1 GiB</option>
              <option value="4096">4 GiB</option>
            </select>
          </label>
          <label>
            加密算法
            <select value={cipher()} onChange={(e) => setCipher(e.currentTarget.value)}>
              <For each={CIPHER_OPTIONS}>
                {(opt) => <option value={opt.value}>{opt.label}</option>}
              </For>
            </select>
          </label>
          <label>
            哈希算法（PRF）
            <select value={hash()} onChange={(e) => setHash(e.currentTarget.value)}>
              <For each={CREATE_HASH_OPTIONS}>
                {(opt) => <option value={opt.value}>{opt.label}</option>}
              </For>
            </select>
          </label>
          <label>
            左侧栏显示名称（可选）
            <input
              name="vc_label"
              autocomplete="off"
              data-1p-ignore="true"
              data-lpignore="true"
              data-bwignore="true"
              placeholder="默认使用文件名"
              value={vLabel()}
              onInput={(e) => setVLabel(e.currentTarget.value)}
            />
          </label>
          <label>
            PIM（可选，留空为默认）
            <input
              type="number"
              min="1"
              max="10000"
              step="1"
              name="vc_pim"
              autocomplete="off"
              placeholder="例如 485"
              value={pim()}
              onInput={(e) => setPim(e.currentTarget.value)}
            />
          </label>
        </div>

        <div class="vault-adv-grid">
          <label>
            卷密码（配密钥文件时可留空）
            <input
              type="password"
              name="vc_pass"
              autocomplete="off"
              data-1p-ignore="true"
              data-lpignore="true"
              data-bwignore="true"
              value={vPass()}
              onInput={(e) => setVPass(e.currentTarget.value)}
            />
          </label>
          <label>
            确认密码
            <input
              type="password"
              name="vc_pass_confirm"
              autocomplete="off"
              data-1p-ignore="true"
              data-lpignore="true"
              data-bwignore="true"
              value={vPass2()}
              onInput={(e) => setVPass2(e.currentTarget.value)}
            />
          </label>
        </div>

        <KeyfileSection
          localKeys={localKeys()}
          uploadedKeys={uploadedKeys()}
          onAddLocal={(rel) => {
            if (!localKeys().includes(rel)) setLocalKeys((prev) => [...prev, rel]);
          }}
          onRemoveLocal={(rel) => setLocalKeys((prev) => prev.filter((x) => x !== rel))}
          onAddUploaded={(added) => setUploadedKeys((prev) => [...prev, ...added].slice(0, 8))}
          onRemoveUploaded={(idx) =>
            setUploadedKeys((prev) => prev.filter((_, i) => i !== idx))
          }
          onError={setProblem}
        />

        <small>标准 VeraCrypt XTS-Plain64 容器（FAT32），与桌面版 VeraCrypt 完全互通。</small>
        <Show when={problem()}>
          <p role="alert">{problem()}</p>
        </Show>
        <div class="actions">
          <button type="button" onClick={props.onClose}>
            取消
          </button>
          <button class="primary" disabled={submitting() || !hasAuth()}>
            {submitting() ? '正在创建并挂载…' : '创建并挂载'}
          </button>
        </div>
      </form>
    </Modal>
  );
}
