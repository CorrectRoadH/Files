// Run with npm --prefix web run test:browser after make build.
// All files, accounts, keys, HTTPS traffic and app downloads are disposable.
import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn, execFileSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
import { once } from 'node:events';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:https';
import { createServer as portProbe } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { chromium } from 'playwright-core';

const project = resolve(import.meta.dirname, '../..');
const bin = resolve(process.env.FILES_BIN || join(project, 'bin/files'));
const host = '127.0.0.1';
const read = (file) => readFileSync(join(project, 'plugins', file), 'utf8');
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const digest = (s) => createHash('sha256').update(s).digest('hex');

async function listen(server) {
  server.listen(0, host);
  await once(server, 'listening');
  return server.address().port;
}

const sdkViewHTML = `<button id="apply" disabled>应用路径</button>
<div id="chosen"></div>
<script>
  const apply = document.querySelector('#apply');
  addEventListener('files:data', ({detail}) => {
    document.querySelector('#chosen').textContent = detail.path;
    apply.disabled = !Object.isFrozen(detail);
  });
  apply.onclick = () => parent.postMessage({type:'action',value:'apply'}, '*');
</script>`;

function sdkV2Fixture(version) {
  const code = `
    export function onSchedule(ctx: Files.Context) {
      ctx.store.set('last', ctx.scheduleId || 'unknown');
    }
    export function run(ctx: Files.Context) {
      if (ctx.action === 'schedule-status') return ctx.ui.message(ctx.store.get('last') || '未运行');
      if (ctx.input === 'apply') return ctx.ui.message('已应用 ' + ctx.session.get('chosen'));
      if (ctx.pickedPaths) {
        const chosen = ctx.pickedPaths[0].join('/');
        ctx.session.set('chosen', chosen);
        return ctx.ui.custom({
          title: '自定义路径预览', html: ${JSON.stringify(sdkViewHTML)}, data: {path: chosen}, height: 200,
          actions: [{label:'返回上一步',back:true},{label:'应用路径',value:'apply'}]
        });
      }
      if (ctx.input === 'pick') {
        return ctx.ui.pickPath({title:'目标位置',mode:'directory',submitLabel:'确认目标',cancelLabel:'返回向导'});
      }
      ctx.session.set('chosen', null);
      return ctx.ui.detail({title:'导出向导',actions:[{label:'选择目标位置',value:'pick'}]});
    }
  `;
  return { code, manifest: {
    api: 1, id: 'sdk-wizard', name: '导出测试插件', version, description: 'SDK v2 验收',
    file: 'sdk-wizard/index.ts', sha256: digest(code), permissions: ['store', 'ui.custom', 'schedule'],
    actions: [
      { id: 'wizard', label: '打开导出向导', slots: ['toolbar'], kind: 'background' },
      { id: 'schedule-status', label: '查看定时结果', slots: ['toolbar'], kind: 'background' },
    ],
    schedules: [{ id: 'daily', label: '每日检查', defaultCron: '0 0 * * *' }],
  }};
}

function sourceServer(t, dir) {
  const cert = join(dir, 'cert.pem'),
    key = join(dir, 'key.pem');
  execFileSync(
    'openssl',
    [
      'req',
      '-new',
      '-newkey',
      'rsa:2048',
      '-nodes',
      '-x509',
      '-days',
      '1',
      '-subj',
      '/CN=' + host,
      '-addext',
      'subjectAltName=IP:' + host,
      '-out',
      cert,
      '-keyout',
      key,
    ],
    { stdio: 'ignore' },
  );
  const smb = JSON.parse(read('catalog.json')).plugins.find((p) => p.id === 'smb');
  const files = new Map([[smb.file, read(smb.file)]]);
  const requests = [];
  const fixture = { smb, version: '1.0.0', requests, cert, offline: false, corrupt: false };
  fixture.server = createServer(
    { cert: readFileSync(cert), key: readFileSync(key) },
    (req, res) => {
      const file = req.url.slice('/source/'.length);
      if (fixture.offline) {
        res.writeHead(503);
        res.end();
        return;
      }
      if (file === 'catalog.json') {
        const version = fixture.version;
        const path = 'counter/' + version + '.ts';
        const code =
          "export function status(ctx: Files.Context): Files.SettingsStatus { return ctx.store.get('authorized') ? { label: '已授权', tone: 'success', detail: '测试账号已连接' } : { label: '未授权', tone: 'warning' }; } export function run(ctx: Files.Context) { if (ctx.action === 'authorize') { ctx.store.set('authorized', true); return { refresh: true }; } if (ctx.action === 'ui') { if (!ctx.input) return ctx.ui.list({ title: '组件库验收', searchPlaceholder: '搜索演示项…', items: [{ title: 'Alpha', subtitle: '第一项', icon: 'tag', tags: [{ text: '核心', tone: 'accent' }], action: { label: '打开表单', value: 'form' } }, { title: 'Beta', subtitle: '第二项', icon: 'file' }] }); if (ctx.input === 'form') return ctx.ui.form({ title: '填写备注', fields: [{ id: 'note', label: '内容', type: 'text', defaultValue: '初始内容', required: true }], submitLabel: '提交表单' }); const data = JSON.parse(ctx.input); return ctx.ui.detail({ title: '提交结果', metadata: [{ label: '内容', value: data.note, copy: true }], toast: { title: '表单已提交', tone: 'success' } }); } const n=(ctx.store.get<number>('count') || 0)+1; ctx.store.set('count',n); return ctx.ui.message('v" +
          version +
          " / '+n); }";
        files.set(path, code);
        const counter = {
          id: 'counter',
          name: '本机计数器',
          description: '浏览器验收',
          api: 1,
          permissions: ['store'],
          version,
          file: path,
          sha256: digest(code),
          fields: [
            { key: 'prefix', label: '前缀', type: 'text', default: '默认前缀' },
            { key: 'suffix', label: '后缀', type: 'text', default: '' },
          ],
          actions: [
            { id: 'authorize', label: '授权测试账号', slots: ['settings'], kind: 'background' },
            { id: 'count', label: '累计次数', slots: ['toolbar'], kind: 'background' },
            { id: 'ui', label: '组件库演示', slots: ['toolbar'], kind: 'background' },
          ],
        };
        res.setHeader('Content-Type', 'application/json');
        const plugins = [smb, counter];
        if (fixture.sdkV2) {
          const sdk = sdkV2Fixture(version);
          files.set(sdk.manifest.file, sdk.code);
          plugins.push(sdk.manifest);
        }
        for (const id of fixture.readers || []) {
          const reader = JSON.parse(read('catalog.json')).plugins.find((p) => p.id === id);
          files.set(reader.file, read(reader.file));
          plugins.push(reader);
        }
        res.end(JSON.stringify({ schema: 1, plugins }));
        return;
      }
      requests.push(file);
      if (!files.has(file)) res.writeHead(404);
      res.end(fixture.corrupt ? 'invalid' : files.get(file));
    },
  );
  t.after(() => fixture.server.close());
  return fixture;
}

async function start(t, dir, fixture) {
  const origin = 'https://' + host + ':' + (await listen(fixture.server));
  const spare = portProbe(),
    port = await listen(spare);
  await new Promise((resolve) => spare.close(resolve));
  const url = 'http://' + host + ':' + port;
  const root = join(dir, 'data');
  mkdirSync(join(root, 'Team'), { recursive: true });
  writeFileSync(join(root, 'Team', 'note.txt'), 'guest');
  // The transport stub checks the UI and credential lifecycle independently
  // of Samba. TestProviderLifecycle covers real servers with FILES_TEST_REMOTE.
  const transport = join(dir, 'transport');
  writeFileSync(
    transport,
    `#!/bin/sh
set -eu
case "$1" in
  obscure) cat >/dev/null; echo opaque ;;
  lsjson)
    test "$RCLONE_CONFIG_FILES_PASS" = opaque
    if [ -f data/book.epub ]; then
      size=$(wc -c < data/book.epub)
      case "$*" in
        *--stat*) printf '{"Name":"book.epub","IsDir":false,"Size":%s}\n' "$size" ;;
        *) printf '[{"Name":"book.epub","IsDir":false,"Size":%s}]\n' "$size" ;;
      esac
    else
      echo '[{"Name":"远程文件夹","IsDir":true,"Size":0}]'
    fi ;;
  cat) test "$RCLONE_CONFIG_FILES_PASS" = opaque; cat data/book.epub ;;
  *) exit 1 ;;
esac
`,
    { mode: 0o700 },
  );
  const child = spawn(bin, [], {
    cwd: dir,
    stdio: ['ignore', 'ignore', 'pipe'],
    env: {
      PATH: process.env.PATH,
      HOME: dir,
      TMPDIR: dir,
      FILES_PORT: String(port),
      FILES_ROOT: root,
      FILES_HOST: host,
      FILES_PLUGIN_ORIGINS: origin,
      FILES_MASTER_KEY: randomBytes(32).toString('base64'),
      SSL_CERT_FILE: fixture.cert,
      RCLONE_BIN: transport,
      HTTPS_PROXY: 'http://127.0.0.1:1',
      NO_PROXY: host,
    },
  });
  let logs = '';
  child.stderr.on('data', (data) => {
    logs += data;
  });
  const exit = once(child, 'exit');
  t.after(async () => {
    if (child.exitCode === null) {
      child.kill('SIGTERM');
      await exit;
    }
  });
  for (let i = 0; i < 120; i++) {
    if (child.exitCode !== null) break;
    try {
      if ((await fetch(url + '/readyz')).ok) return { url, origin, root };
    } catch {}
    await delay(50);
  }
  throw Error('Files did not become ready. ' + logs);
}

test(
  'install, update, settings, selection and account isolation',
  { timeout: 90000 },
  async (t) => {
    const dir = mkdtempSync(join(tmpdir(), 'files-browser-'));
    const cleanup = [];
    // Run cleanup in reverse order so the server cannot outlive its root.
    t.after(async () => {
      try {
        for (const f of cleanup.reverse()) await f();
      } finally {
        rmSync(dir, { recursive: true, force: true });
      }
    });
    const resources = { after: (fn) => cleanup.push(fn) };
    const fixture = sourceServer(resources, dir);
    const { url, origin, root } = await start(resources, dir, fixture);
    const executablePath =
      process.env.CHROMIUM_PATH || execFileSync('which', ['chromium'], { encoding: 'utf8' }).trim();
    const browser = await chromium.launch({ executablePath, headless: true });
    resources.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 1366, height: 860 }, locale: 'zh-CN' });
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    page.setDefaultTimeout(8000);
    const click = (name, scope = page) => button(scope, name).click();
    const tab = (name) => page.getByRole('tab', { name }).click();
    const api = (path, data = {}) =>
      page.evaluate(
        async ([path, data]) => {
          const r = await fetch('/api/' + path, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
            body: JSON.stringify(data),
          });
          return { status: r.status, data: await r.json() };
        },
        [path, data],
      );
    const password = randomBytes(18).toString('hex');
    await page.goto(url);
    await button(page, '创建管理员并进入').waitFor();
    await page.locator('[name=user]').fill('owner');
    for (const name of ['password', 'confirm'])
      await page.locator('[name=' + name + ']').fill(password);
    await click('创建管理员并进入');
    await button(page, 'Team').waitFor();
    assert.deepEqual((await api('session')).data.apps, []);
    await click('插件');
    await tab('来源');
    await page.locator('input[placeholder*="owner"]').fill(origin + '/source/catalog.json');
    await click('添加来源');
    await page.getByText('2 个插件', { exact: false }).waitFor();
    await tab('插件市场');
    const card = (title) => page.locator('.market-card').filter({ hasText: title });
    const installed = (title) => page.locator('.installed-card').filter({ hasText: title });
    await click('安装', card('SMB 共享'));
    await click('取消', page.locator('dialog'));
    assert.deepEqual(fixture.requests, []);
    for (const name of ['SMB 共享', '本机计数器']) {
      await click('安装', card(name));
      await click('下载并安装');
      await page.locator('dialog').waitFor({ state: 'hidden' });
    }
    assert.deepEqual(fixture.requests, [fixture.smb.file, 'counter/1.0.0.ts']);

    assert.equal(await button(page.locator('aside'), '本机计数器 设置').count(), 0);
    await tab(/已安装/);
    await click('设置', installed('本机计数器'));
    await page.waitForURL(/#\/settings\/counter$/);
    await page.getByText('未授权', { exact: true }).waitFor();
    await click('授权测试账号', page.getByRole('region', { name: '账号与操作' }));
    await page.getByText('测试账号已连接', { exact: true }).waitFor();
    const prefix = page.getByLabel('前缀');
    await prefix.fill('自定义前缀');
    await page.getByLabel('后缀').fill('自定义后缀');
    await click('保存设置');
    await page.getByText('设置已保存', { exact: true }).waitFor();
    await click('恢复默认');
    assert.equal(await prefix.inputValue(), '默认前缀');
    assert.equal(await page.getByLabel('后缀').inputValue(), '');
    await click('保存设置');
    await page.getByText('设置已保存', { exact: true }).waitFor();
    await page.reload();
    await page.waitForURL(/#\/settings\/counter$/);
    await page.getByText('已授权', { exact: true }).waitFor();
    assert.equal(await prefix.inputValue(), '默认前缀');

    await click('SMB 共享 设置');
    assert.equal(await page.getByText('设置已保存', { exact: true }).count(), 0);
    await page.getByLabel('显示名称').fill('测试 NAS');
    const connect = await button(page, '连接并浏览').boundingBox();
    assert.ok(connect && connect.y + connect.height <= page.viewportSize().height);
    for (const [key, value] of Object.entries({
      password,
      host: '127.0.0.1',
      share: 'Books',
      user: 'test',
    })) {
      await page.locator('[data-field=' + key + ']').fill(value);
    }
    // Editing non-password fields must keep the typed password intact.
    assert.equal(await page.locator('[data-field=password]').inputValue(), password);
    await page.setViewportSize({ width: 1366, height: 470 });
    await page.locator('.side-scroll').evaluate((nav) => (nav.scrollTop = nav.scrollHeight));
    await click('连接并浏览');
    await button(page, '远程文件夹').waitFor();
    assert.ok(
      await button(page.locator('aside'), '测试 NAS').evaluate((el) => {
        const row = el.getBoundingClientRect();
        const nav = el.closest('.side-scroll').getBoundingClientRect();
        return (
          el.getAttribute('aria-current') === 'location' &&
          row.top >= nav.top &&
          row.bottom <= nav.bottom
        );
      }),
    );
    await page.setViewportSize({ width: 1366, height: 860 });
    assert.ok(!JSON.stringify((await api('session')).data).includes(password));
    await page.reload();
    await click('测试 NAS');
    await button(page, '远程文件夹').waitFor();
    await click('本地文件', page.locator('aside'));
    // Default new filename must be confirmable immediately, and trash purge requires confirmation.
    await click('新建');
    await click('新建文件');
    await click('确认', page.locator('dialog'));
    await button(page, '未命名.txt').waitFor();
    await button(page, '操作 未命名.txt').click();
    await click('移入回收站');
    await click('确认移入回收站', page.locator('dialog'));
    await click('回收站', page.locator('aside'));
    await click('永久删除');
    await button(page, '确认永久删除').waitFor();
    await click('确认永久删除');
    await page.getByText('回收站为空').waitFor();
    // Starring a folder lets the user remove it right from the sidebar.
    await click('本地文件', page.locator('aside'));
    await button(page, 'Team').waitFor();
    // Keyboard navigation (ArrowDown + Enter + Backspace) and browser Back/Forward history.
    await page.keyboard.press('ArrowDown');
    await page.keyboard.press('Enter');
    await page.waitForURL(/#\/browse\/Team$/);
    await button(page, 'note.txt').waitFor();
    await page.keyboard.press('Backspace');
    await page.waitForURL(/#\/browse\/$/);
    await button(page, 'Team').waitFor();
    await page.goBack();
    await page.waitForURL(/#\/browse\/Team$/);
    await button(page, 'note.txt').waitFor();
    await page.goForward();
    await page.waitForURL(/#\/browse\/$/);
    await button(page, 'Team').waitFor();
    // TanStack Hotkeys: ? cheatsheet modal, G->J / G->H sequences, and Mod+K palette.
    await page.keyboard.press('Shift+?');
    await page.locator('dialog').getByText('搜索与命令面板', { exact: true }).waitFor();
    await page.keyboard.press('Escape');
    await page.locator('dialog').waitFor({ state: 'detached' });
    await page.keyboard.press('g');
    await page.keyboard.press('j');
    await page.waitForURL(/#\/jobs$/);
    await page.keyboard.press('g');
    await page.keyboard.press('h');
    await page.waitForURL(/#\/browse\/$/);
    await button(page, 'Team').waitFor();
    await page.keyboard.press('Control+k');
    await page.getByPlaceholder(/搜索/).waitFor();
    await page.keyboard.press('Escape');
    await button(page, 'Team').click();
    await page.getByTitle('收藏此文件夹').click();
    await button(page.locator('aside'), '取消收藏 Team').waitFor();
    await button(page.locator('aside'), '取消收藏 Team').click();
    assert.equal(await button(page.locator('aside'), '取消收藏 Team').count(), 0);
    await click('本地文件', page.locator('aside'));
    await click('累计次数');
    await page.getByText('v1.0.0 / 1', { exact: true }).waitFor();
    await page.keyboard.press('Escape');
    // Verify Raycast-style host UI library: List search -> Form prefill -> Detail + Toast.
    await click('组件库演示');
    await page.getByPlaceholder('搜索演示项…').fill('Alpha');
    assert.equal(await page.getByText('Beta', { exact: true }).count(), 0);
    await click('打开表单', page.locator('dialog'));
    assert.equal(await page.locator('dialog [name=note]').inputValue(), '初始内容');
    await page.locator('dialog [name=note]').fill('已更新内容');
    await click('提交表单', page.locator('dialog'));
    await page.locator('dialog').getByText('已更新内容', { exact: true }).waitFor();
    await page.getByText('表单已提交', { exact: true }).waitFor();
    await page.keyboard.press('Escape');

    await click('插件');
    await tab(/已安装/);
    await click('停用', installed('SMB 共享'));
    await button(installed('SMB 共享'), '启用').waitFor();
    assert.equal(await button(page, '测试 NAS').count(), 0);
    assert.equal(await button(page, 'SMB 共享 设置').count(), 0);
    await click('启用', installed('SMB 共享'));
    await button(page, '测试 NAS').waitFor();

    const counter = installed('本机计数器');
    await click('停用', counter);
    await button(counter, '启用').waitFor();
    fixture.version = '1.0.1';
    await click('检查更新');
    await button(page.locator('aside'), '插件').locator('b').getByText('1', { exact: true }).waitFor();
    await click('更新至 1.0.1', counter);
    assert.equal(fixture.requests.length, 2);
    fixture.corrupt = true;
    await click('确认更新');
    await page.locator('dialog [role=alert]').waitFor();
    const current = async () => (await api('session')).data.apps.find((a) => a.id === 'counter');
    assert.equal((await current()).version, '1.0.0');
    fixture.corrupt = false;
    await click('确认更新');
    await page.locator('dialog').waitFor({ state: 'hidden' });
    assert.equal((await current()).version, '1.0.1');
    assert.equal((await current()).enabled, false);
    assert.equal(fixture.requests.length, 4);
    await click('启用', counter);
    await button(counter, '停用').waitFor();
    fixture.offline = true;
    await click('检查更新');
    await page
      .getByText(/显示上次同步的目录/)
      .first()
      .waitFor();
    fixture.offline = false;
    const stale = page.locator('.source-warning').filter({ hasText: '显示上次同步的目录' });
    await click('重试', stale);
    await stale.waitFor({ state: 'hidden' });
    await click('本地文件', page.locator('aside'));
    await click('累计次数');
    await page.getByText('v1.0.1 / 2', { exact: true }).waitFor();
    await page.keyboard.press('Escape');

    // Fill the queue above the host's simultaneous request budget. A paused
    // transfer must resume on the server-confirmed offset.
    const folder = join(dir, 'uploads');
    mkdirSync(join(folder, 'nested'), { recursive: true });
    for (let i = 0; i < 12; i++) writeFileSync(join(folder, 'nested', i + '.txt'), 'content ' + i);
    await click('上传');
    await page.locator('input[webkitdirectory]').setInputFiles(folder);
    await page.getByText(/12 \/ 12 已完成/).waitFor();
    for (let i = 0; i < 12; i++)
      assert.equal(
        readFileSync(join(root, 'uploads', 'nested', i + '.txt'), 'utf8'),
        'content ' + i,
      );
    await click('关闭', page.locator('dialog'));
    await click('上传');
    const offsets = [];
    let release;
    const blocked = new Promise((resolve) => {
      release = resolve;
    });
    const second = new Promise((resolve) =>
      page.route('**/api/uploads/chunk?**', async (route) => {
        offsets.push(Number(new URL(route.request().url()).searchParams.get('offset')));
        if (offsets.length === 2) {
          resolve();
          await blocked;
          // Force this in-flight chunk to be lost, even if Chromium races the pause.
          await route.abort('aborted').catch(() => {});
          return;
        }
        await route.continue().catch(() => {});
      }),
    );
    const bytes = Buffer.alloc(9 * 1024 * 1024, 19);
    await page
      .locator('input[type=file]:not([webkitdirectory])')
      .first()
      .setInputFiles({ name: 'resume.bin', mimeType: 'application/octet-stream', buffer: bytes });
    await second;
    await click('暂停');
    await button(page, '继续上传').waitFor();
    release();
    await click('继续上传');
    await page.getByText(/1 \/ 1 已完成/).waitFor();
    assert.deepEqual(offsets, [0, 4194304, 4194304, 8388608]);
    assert.ok(readFileSync(join(root, 'resume.bin')).equals(bytes));
    await click('关闭', page.locator('dialog'));

    fixture.readers = ['duplicates'];
    await click('插件');
    await click('检查更新');
    await tab('插件市场');
    await click('安装', card('重复文件查找'));
    await click('下载并安装');
    await page.locator('dialog').waitFor({ state: 'hidden' });

    const folderName = '资料夹';
    mkdirSync(join(root, folderName, 'nested'), { recursive: true });
    writeFileSync(join(root, folderName, '原件.txt'), 'duplicate content');
    writeFileSync(join(root, folderName, '.included'), 'hidden user data');
    writeFileSync(join(root, folderName, 'nested', '副本.txt'), 'duplicate content');
    symlinkSync('../resume.bin', join(root, folderName, 'skip-link'));
    await click('本地文件', page.locator('aside'));
    await click('显示');
    await page.getByTitle('分栏视图').click();
    await page.keyboard.press('Escape');
    await click(folderName);
    await click('nested');
    const menu = page.getByRole('menu');
    const sideFolder = button(page.locator('.path-column'), folderName);
    await sideFolder.click({ button: 'right' });
    for (const name of ['下载', '打开', '复制', '重命名', '收藏', '详细信息', '移入回收站']) {
      await button(menu, name).waitFor();
    }
    const download = page.waitForEvent('download');
    await click('下载', menu);
    const directoryZip = await download;
    assert.equal(directoryZip.suggestedFilename(), folderName + '.zip');
    const directoryZipPath = join(dir, 'directory.zip');
    await directoryZip.saveAs(directoryZipPath);
    assert.match(execFileSync('unzip', ['-t', directoryZipPath], { encoding: 'utf8' }), /No errors detected/);
    const entries = execFileSync('unzip', ['-Z1', directoryZipPath], { encoding: 'utf8' });
    assert.equal(entries.trim().split('\n').length, 5);
    assert.match(entries, /\.included$/m);
    assert.doesNotMatch(entries, /skip-link/);

    await sideFolder.click({ button: 'right' });
    const scanResponse = page.waitForResponse((response) =>
      response.url().endsWith('/plugins/invoke') && response.request().postDataJSON()?.hook === 'run',
    );
    await click('查找文件夹中的重复文件', menu);
    const scan = await (await scanResponse).json();
    assert.ok(scan.job, JSON.stringify(scan));
    await click('后台任务', page.locator('aside'));
    await click('查看结果');
    await page.locator('dialog').getByText('副本.txt', { exact: true }).waitFor();
    await page.keyboard.press('Escape');

    await click('本地文件', page.locator('aside'));
    for (const name of [folderName, 'resume.bin']) {
      await page.getByRole('checkbox', { name: '选择 ' + name, exact: true }).click();
    }
    const multiple = page.waitForEvent('download');
    await click('下载', page.getByRole('toolbar', { name: '批量操作' }));
    const multiZip = await multiple;
    assert.equal(multiZip.suggestedFilename(), 'Files.zip');
    const multiZipPath = join(dir, 'selection.zip');
    await multiZip.saveAs(multiZipPath);
    assert.match(execFileSync('unzip', ['-t', multiZipPath], { encoding: 'utf8' }), /No errors detected/);

    mkdirSync(join(root, 'Team', 'shared', 'private'), { recursive: true });
    writeFileSync(join(root, 'Team', 'shared', 'public.txt'), 'public');
    writeFileSync(join(root, 'Team', 'shared', 'private', 'secret.txt'), 'private');
    const memberNewPassword = randomBytes(18).toString('hex');
    assert.equal(
      (
        await api('admin/create', {
          account: {
            user: 'member',
            root: ['Team'],
            grants: ['read', 'download'],
            rules: [{ path: ['shared', 'private'], deny: ['download'] }],
          },
          password,
        })
      ).status,
      200,
    );
    // Admin resets member's password via UI.
    page.once('dialog', (d) => d.accept());
    await page.getByRole('button', { name: '账号与安全' }).click();
    await click('用户、组和活动');
    await page.getByLabel('选择用户', { exact: true }).selectOption('member');
    await page.locator('[name=resetPassword]').fill(memberNewPassword);
    await click('重置密码');
    await page.getByText('已重置密码并注销该账号会话').waitFor();
    await page.setViewportSize({ width: 390, height: 844 });
    await click('打开侧栏');
    await click('插件');
    await tab('插件市场');
    await card('本机计数器').waitFor();
    assert.ok(
      await page.evaluate(() => document.querySelector('main').scrollWidth <= window.innerWidth),
    );
    await click('打开侧栏');
    await click('退出登录');
    await page.locator('input[name=user]').fill('member');
    await page.locator('input[name=password]').fill(memberNewPassword);
    await click('登录');
    await button(page, 'note.txt').waitFor();
    assert.equal(await button(page, '测试 NAS').count(), 0);
    assert.equal(await button(page, '插件').count(), 0);
    assert.equal((await api('plugins/sources')).status, 403);
    assert.equal(
      (await api('jobs/submit', { operation: 'trash', paths: [['note.txt']] })).status,
      403,
    );

    const memberArchive = await page.request.get(url + '/api/media/download', {
      params: { path: JSON.stringify(['shared']) },
    });
    assert.equal(memberArchive.status(), 200);
    const memberZip = join(dir, 'member.zip');
    writeFileSync(memberZip, await memberArchive.body());
    assert.equal(execFileSync('unzip', ['-Z1', memberZip], { encoding: 'utf8' }), 'shared/\nshared/public.txt\n');

    // Non-admin member rooted at Team must only see files under Team in Cmd+K search.
    await page.setViewportSize({ width: 1366, height: 860 });
    await page.keyboard.press('Control+k');
    const memberSearch = page.locator('.search-dialog input[aria-label="搜索词"]');
    await memberSearch.waitFor();
    await memberSearch.fill('note');
    await page.locator('.search-hit').filter({ hasText: 'note.txt' }).waitFor();
    assert.equal(await page.locator('.search-hit').filter({ hasText: 'resume.bin' }).count(), 0);
    assert.equal(await page.locator('.search-reindex-btn').count(), 0);
    await page.keyboard.press('Escape');

    assert.deepEqual(errors, []);
  },
);

test(
  'Cmd+K streaming search, filters, highlights, content search, and reindex',
  { timeout: 60000 },
  async (t) => {
    const dir = mkdtempSync(join(tmpdir(), 'files-search-e2e-'));
    const cleanup = [];
    t.after(async () => {
      try {
        for (const f of cleanup.reverse()) await f();
      } finally {
        rmSync(dir, { recursive: true, force: true });
      }
    });
    const resources = { after: (fn) => cleanup.push(fn) };
    const fixture = sourceServer(resources, dir);
    const { url, root } = await start(resources, dir, fixture);

    mkdirSync(join(root, '情报中心', '归档'), { recursive: true });
    writeFileSync(
      join(root, '情报中心', '2026_情报分析.md'),
      '# 情报分析报告\n\n核心发现：跨周期流动性拐点信号。\n',
    );
    writeFileSync(join(root, '情报中心', '情报分析.txt'), '普通备注文本');
    writeFileSync(
      join(root, '情报中心', '归档', 'clip.mp4'),
      Buffer.concat([Buffer.from([0, 1, 2, 0]), Buffer.from('跨周期流动性拐点信号')]),
    );

    const executablePath =
      process.env.CHROMIUM_PATH || execFileSync('which', ['chromium'], { encoding: 'utf8' }).trim();
    const browser = await chromium.launch({ executablePath, headless: true });
    resources.after(() => browser.close());
    const page = await browser.newPage({ viewport: { width: 1366, height: 860 }, locale: 'zh-CN' });
    const errors = [];
    page.on('pageerror', (e) => errors.push(e.message));
    page.setDefaultTimeout(8000);

    const password = randomBytes(18).toString('hex');
    await page.goto(url);
    await button(page, '创建管理员并进入').waitFor();
    await page.locator('[name=user]').fill('owner');
    for (const name of ['password', 'confirm'])
      await page.locator('[name=' + name + ']').fill(password);
    await button(page, '创建管理员并进入').click();
    await button(page, '情报中心').waitFor();

    // Open Cmd+K palette and verify filter syntax chips + admin reindex button.
    await page.keyboard.press('Control+k');
    const input = page.locator('.search-dialog input[aria-label="搜索词"]');
    await input.waitFor();
    await page.locator('.search-filter-chip').filter({ hasText: 'ext:pdf' }).waitFor();
    await page.locator('.search-reindex-btn').waitFor();

    // Filename streaming search with Chinese query + keyword highlight.
    await input.fill('情报分析');
    await page.locator('.search-hit').filter({ hasText: '情报分析.txt' }).waitFor();
    await page.locator('.search-hit').filter({ hasText: '2026_情报分析.md' }).waitFor();
    assert.ok((await page.locator('.search-hit mark.search-hl').count()) >= 2);
    await page.locator('.search-count').filter({ hasText: /找到 \d+ 项/ }).waitFor();

    // Filter with ext:md + keyword narrows strictly to Markdown file.
    await input.fill('ext:md 情报');
    await page.locator('.search-hit').filter({ hasText: '2026_情报分析.md' }).waitFor();
    await page.locator('.search-count').filter({ hasText: /找到 1 项/ }).waitFor();
    assert.equal(await page.locator('.search-hit').filter({ hasText: '情报分析.txt' }).count(), 0);

    // Content search streams matching snippet from .md while skipping binary .mp4.
    await page.locator('.search-pill.content-toggle').click();
    await input.fill('跨周期流动性拐点信号');
    await input.press('Enter');
    await page.locator('.search-hit').filter({ hasText: '2026_情报分析.md' }).waitFor();
    await page
      .locator('.search-hit-snippet mark.search-hl')
      .filter({ hasText: '跨周期流动性拐点信号' })
      .waitFor();
    assert.equal(await page.locator('.search-hit').filter({ hasText: 'clip.mp4' }).count(), 0);

    // Trigger manual admin reindex without errors.
    await page.locator('.search-reindex-btn').click();
    await page.keyboard.press('Escape');
    await page.locator('.search-dialog').waitFor({ state: 'detached' });

    assert.deepEqual(errors, []);
  },
);

test('column folder menu targets the parent path and keeps shared columns mounted', { timeout: 30000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'files-columns-'));
  const cleanup = [];
  t.after(async () => {
    try {
      for (const f of cleanup.reverse()) await f();
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
  const resources = { after: (fn) => cleanup.push(fn) };
  const { url, root } = await start(resources, dir, sourceServer(resources, dir));
  mkdirSync(join(root, 'Sibling'));
  mkdirSync(join(root, 'Team', 'Sibling'));
  const executablePath =
    process.env.CHROMIUM_PATH || execFileSync('which', ['chromium'], { encoding: 'utf8' }).trim();
  const browser = await chromium.launch({ executablePath, headless: true });
  resources.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1366, height: 860 } });
  page.setDefaultTimeout(5000);
  await page.goto(url);
  const password = randomBytes(18).toString('hex');
  await page.locator('[name=user]').fill('owner');
  for (const name of ['password', 'confirm'])
    await page.locator('[name=' + name + ']').fill(password);
  await button(page, '创建管理员并进入').click();
  await page.getByTitle('显示与分组选项').click();
  const body = page.locator('.file-body');
  await body.evaluate((el) => {
    const animate = el.animate.bind(el);
    el.animate = (...args) => {
      el.dataset.transitions = String(Number(el.dataset.transitions || 0) + 1);
      return animate(...args);
    };
  });
  await page.getByTitle('分栏视图').click();
  assert.equal(await body.getAttribute('data-transitions'), '1');
  await page.keyboard.press('Escape');
  await button(page, 'Team').click();
  const first = page.locator('.path-column').first();
  const sibling = button(first, 'Sibling');
  await sibling.waitFor();
  const original = await first.elementHandle();
  assert.equal(await body.getAttribute('data-transitions'), '2');
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const pending = Promise.withResolvers();
  await page.route('**/providers/local/list', (route) => pending.resolve(route), { times: 1 });
  await button(body, 'Sibling').click();
  const request = await pending.promise;
  assert.equal(await button(body, 'note.txt').isVisible(), true);
  await request.continue();
  await page.waitForURL('**/#/browse/Team/Sibling');
  await page.locator('.path-column').nth(1).waitFor();
  assert.equal(await original.evaluate((el) => el.isConnected), true);
  assert.equal(await body.getAttribute('data-transitions'), '2');

  async function trash(folder, path) {
    await folder.click({ button: 'right' });
    await button(page.locator('.context-menu'), '移入回收站').click();
    await page.locator('dialog p').filter({ hasText: path + ' 将移入回收站' }).waitFor();
    await button(page.locator('dialog'), '确认移入回收站').click();
    await folder.waitFor({ state: 'hidden' });
  }
  await trash(sibling, '/Sibling');
  await button(page.locator('.path-column').nth(1), 'Sibling').waitFor();
  await trash(button(first, 'Team'), '/Team');
  await page.waitForURL('**/#/browse/');
  assert.equal(await page.locator('.file-row').count(), 0);
});

test('ebook and continuous comic readers render and restore progress', { timeout: 75000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'files-comic-'));
  const cleanup = [];
  t.after(async () => {
    try {
      for (const f of cleanup.reverse()) await f();
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
  const resources = { after: (fn) => cleanup.push(fn) };
  const fixture = sourceServer(resources, dir);
  fixture.readers = ['comic', 'ebook'];
  const { url, root, origin } = await start(resources, dir, fixture);
  const executablePath =
    process.env.CHROMIUM_PATH || execFileSync('which', ['chromium'], { encoding: 'utf8' }).trim();
  const browser = await chromium.launch({ executablePath, headless: true });
  resources.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1366, height: 860 } });
  page.setDefaultTimeout(5000);
  await page.goto(url);
  const password = randomBytes(18).toString('hex');
  await page.locator('[name=user]').fill('owner');
  for (const name of ['password', 'confirm'])
    await page.locator('[name=' + name + ']').fill(password);
  await button(page, '创建管理员并进入').click();
  const png = await page.evaluate(() => {
    const canvas = document.createElement('canvas');
    canvas.width = 200;
    canvas.height = 300;
    canvas.getContext('2d').fillRect(0, 0, 200, 300);
    return canvas.toDataURL().split(',')[1];
  });
  execFileSync('python3', ['-c', [
    'import sys, zipfile',
    'data = sys.stdin.buffer.read()',
    'with zipfile.ZipFile(sys.argv[1], "w") as z:',
    '    for i in range(20): z.writestr(f"{i:03}.png", data)',
  ].join('\n'), join(root, 'volume.cbz')], { input: Buffer.from(png, 'base64') });
  execFileSync('python3', [join(import.meta.dirname, 'ebook-fixtures.py'), root], {
    input: Buffer.from(png, 'base64'),
  });
  await button(page, '插件').click();
  await page.getByRole('tab', { name: '来源' }).click();
  await page.locator('input[placeholder*="owner"]').fill(origin + '/source/catalog.json');
  await button(page, '添加来源').click();
  await page.getByText('4 个插件').waitFor();
  await page.getByRole('tab', { name: '插件市场' }).click();
  for (const name of ['漫画阅读器', '电子书阅读器', 'SMB 共享']) {
    await button(page.locator('.market-card').filter({ hasText: name }), '安装').click();
    await button(page, '下载并安装').click();
    await page.locator('dialog').waitFor({ state: 'hidden' });
  }
  await button(page.locator('aside'), '本地文件').click();
  const pageErrors = [];
  page.on('pageerror', (err) => pageErrors.push(err.message));
  const probes = [];
  await page.route(/ebook-probe|reader-probe\.invalid/, (route) => {
    probes.push(route.request().url());
    return route.abort();
  });
  const reader = page.locator('dialog.book-reader');
  async function chapter(locate) {
    const end = Date.now() + 5000;
    while (Date.now() < end) {
      for (const frame of page.frames().filter((f) => f.url() === 'about:srcdoc')) {
        const locator = locate(frame);
        if (await locator.count().catch(() => 0)) return locator;
      }
      await delay(30);
    }
    throw Error('Expected ebook content was not rendered: ' + String(locate));
  }
  const rendererFlow = (flow) => page.waitForFunction((value) =>
    document.querySelector('foliate-view')?.renderer?.getAttribute('flow') === value, flow);
  const closeBook = async () => {
    await button(reader, '关闭').click();
    await reader.waitFor({ state: 'hidden' });
  };
  await button(page, 'book.epub').click();
  await (await chapter((frame) => frame.getByAltText('测试封面'))).evaluate((img) => img.decode());
  const bookFrame = page.frames().find((frame) => frame.url() === 'about:srcdoc');
  assert.equal(await (await bookFrame.frameElement()).getAttribute('sandbox'), 'allow-same-origin');
  assert.deepEqual(await reader.boundingBox(), { x: 0, y: 0, ...page.viewportSize() });
  await page.keyboard.press('ArrowRight');
  await chapter((frame) => frame.getByRole('heading', { name: 'Read me' }));
  await (await chapter((frame) => frame.getByAltText('章节插图'))).evaluate((img) => img.decode());
  assert.equal(await (await chapter((frame) => frame.locator('h1'))).evaluate((h) => getComputedStyle(h).color), 'rgb(12, 90, 87)');
  await chapter((frame) => frame.getByText('Table cell'));
  await chapter((frame) => frame.getByText('fn main() { return; }'));
  await button(reader, '目录').click();
  const toc = reader.getByRole('complementary', { name: '书籍目录' });
  await button(toc, '小节').click();
  await toc.locator('[aria-current="location"]').filter({ hasText: '小节' }).waitFor();
  await (await chapter((frame) => frame.getByRole('link', { name: 'Read footnote' }))).click();
  await chapter((frame) => frame.getByText('This is the footnote.'));
  await button(toc, '小节').click();
  await chapter((frame) => frame.getByRole('heading', { name: 'Nested heading' }));
  await (await chapter((frame) => frame.getByRole('link', { name: 'External link' }))).click();
  assert.deepEqual(probes, []);
  assert.equal(await page.locator('html').getAttribute('data-ebook-script'), null);

  await page.keyboard.press('f');
  const search = reader.getByRole('complementary', { name: '书内搜索' });
  await search.getByRole('searchbox').fill('NeedleInBook');
  await search.getByRole('searchbox').press('Enter');
  await search.locator('mark').filter({ hasText: 'NeedleInBook' }).click();
  await chapter((frame) => frame.getByText(/NeedleInBook appears/));
  await button(reader, '排版设置').click();
  await reader.getByLabel('主题').selectOption('sepia');
  await reader.getByRole('slider', { name: '字号' }).fill('24');
  assert.equal(await (await chapter((frame) => frame.locator('body'))).evaluate((el) => getComputedStyle(el).fontSize), '24px');
  await reader.getByLabel('阅读模式').selectOption('scrolled');
  await rendererFlow('scrolled');
  await button(reader, '排版设置').click();
  await button(reader, '下一页').click();
  await button(reader, '下一页').click();
  const percentage = reader.locator('.ebook-location span').last();
  const beforeClose = await percentage.textContent();
  assert.ok(Number.parseFloat(beforeClose) > 1, beforeClose);
  await closeBook();
  await button(page, 'book.epub').click();
  await chapter((frame) => frame.getByRole('heading', { name: 'Read me' }));
  await reader.locator('.ebook[data-theme="sepia"]').waitFor();
  await rendererFlow('scrolled');
  const reopened = await percentage.textContent();
  assert.ok(Math.abs(Number.parseFloat(reopened) - Number.parseFloat(beforeClose)) <= 1, { beforeClose, reopened });
  assert.equal(await (await chapter((frame) => frame.locator('body'))).evaluate((el) => getComputedStyle(el).fontSize), '24px');
  await page.keyboard.press('Escape');
  await reader.waitFor({ state: 'hidden' });

  for (const [file, title] of [['legacy.mobi', 'Legacy MOBI'], ['modern.azw3', 'KF8 body'],
    ['modern.kf8', 'KF8 body'], ['fiction.fb2', 'FB2 body']]) {
    await button(page, file).click();
    await button(reader, '下一页').waitFor();
    if (file.endsWith('.fb2') && !(await Promise.all(page.frames().map((frame) => frame.getByText(title, { exact: true }).count().catch(() => 0)))).some(Boolean)) {
      await button(reader, '下一页').click();
    }
    await chapter((frame) => frame.getByText(title, { exact: true }));
    await closeBook();
    const thumb = await page.request.get(url + '/api/media/thumbnail?' + new URLSearchParams({path: JSON.stringify([file])}));
    assert.equal(thumb.headers()['content-type'], 'image/png', file);
  }

  await button(page, 'protected.azw3').click();
  await reader.getByRole('alert').filter({ hasText: 'DRM 保护' }).waitFor();
  await reader.getByRole('link', { name: '下载电子书' }).waitFor();
  await closeBook();
  await button(page, 'broken.epub').click();
  await reader.getByRole('alert').filter({ hasText: '无法读取这本电子书' }).waitFor();
  await closeBook();
  await button(page, 'fixed.epub').click();
  await chapter((frame) => frame.getByText('Fixed page one', { exact: true }));
  await button(reader, '下一页').click();
  await chapter((frame) => frame.getByText('Fixed page two', { exact: true }));
  await closeBook();

  await button(page, 'SMB 共享 设置').click();
  await page.getByLabel('显示名称').fill('书籍共享');
  for (const [key, value] of Object.entries({ password, host: '127.0.0.1', share: 'Books', user: 'test' })) {
    await page.locator('[data-field=' + key + ']').fill(value);
  }
  await button(page, '连接并浏览').click();
  await button(page, 'book.epub').click();
  await (await chapter((frame) => frame.getByAltText('测试封面'))).evaluate((img) => img.decode());
  await closeBook();
  await button(page.locator('aside'), '本地文件').click();

  assert.deepEqual(pageErrors, []);
  assert.deepEqual(probes, []);
  await button(page, 'volume.cbz').click();
  const strip = page.locator('.comic-strip');
  await strip.waitFor();
  for (const size of [{ width: 1366, height: 860 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(size);
    const bounds = await page.locator('dialog').boundingBox();
    assert.deepEqual(bounds, { x: 0, y: 0, ...size });
    assert.ok((await strip.boundingBox()).height > size.height * 0.85);
    const firstImage = strip.locator('img').first();
    await firstImage.evaluate((img) => img.decode());
    const image = await firstImage.boundingBox();
    assert.ok(Math.abs(image.height - image.width * 1.5) < 1, 'page retains its 2:3 proportions');
    assert.ok(Math.abs(image.y - (await strip.boundingBox()).y) < 1, 'no gap above first page');
  }
  await strip.evaluate((el) => { el.scrollTop = el.children[7].offsetTop; });
  await page.getByAltText('第 8 页', { exact: true }).waitFor();
  await page.locator('.comic-position[aria-valuetext="8 / 20"]').waitFor();
  await button(page.locator('dialog'), '关闭').click();
  await strip.waitFor({ state: 'hidden' });
  await button(page, 'volume.cbz').click();
  await page.locator('.comic-position[aria-valuetext="8 / 20"]').waitFor();
  await page.getByLabel('阅读模式').selectOption('spread');
  await page.locator('.comic-position').fill('8');
  await page.getByLabel('翻页方向').selectOption('rtl');
  await page.getByLabel('缩放').selectOption('width');
  await page.locator('.comic-spread[dir=rtl]').getByAltText('第 9 页', { exact: true }).waitFor();
  await page.keyboard.press('Escape');
  await page.locator('dialog').waitFor({ state: 'hidden' });
  await button(page, 'volume.cbz').click();
  await page.locator('.comic-paged[data-fit=width] .comic-spread[dir=rtl]').waitFor();
  assert.equal(await page.getByLabel('阅读模式').inputValue(), 'spread');
  assert.equal(await page.getByLabel('翻页方向').inputValue(), 'rtl');
  assert.equal(await page.getByLabel('缩放').inputValue(), 'width');
  const position = page.locator('.comic-position');
  assert.equal(await position.getAttribute('aria-valuetext'), '8 / 20');
  await page.locator('.comic-paged').press('ArrowLeft');
  assert.equal(await position.getAttribute('aria-valuetext'), '10 / 20');
  await page.keyboard.press('Escape');
  await page.locator('dialog').waitFor({ state: 'hidden' });
});

test('task history filters, retries selected jobs and clears only completed records', { timeout: 35000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'files-jobs-'));
  const cleanup = [];
  t.after(async () => {
    try {
      for (const f of cleanup.reverse()) await f();
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
  const resources = { after: (fn) => cleanup.push(fn) };
  const fixture = sourceServer(resources, dir);
  const { url, root } = await start(resources, dir, fixture);
  const executablePath =
    process.env.CHROMIUM_PATH || execFileSync('which', ['chromium'], { encoding: 'utf8' }).trim();
  const browser = await chromium.launch({ executablePath, headless: true });
  resources.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1366, height: 860 } });
  page.setDefaultTimeout(5000);
  await page.goto(url);
  const password = randomBytes(18).toString('hex');
  await page.locator('[name=user]').fill('owner');
  for (const name of ['password', 'confirm'])
    await page.locator('[name=' + name + ']').fill(password);
  await button(page, '创建管理员并进入').click();
  const errors = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await button(page, 'Team').waitFor();
  mkdirSync(join(root, 'archive'));
  for (const name of ['one.txt', 'two.txt', 'done.txt']) {
    writeFileSync(join(root, name), name);
    if (name !== 'done.txt') writeFileSync(join(root, 'archive', name), 'existing');
    const response = await page.request.post(url + '/api/jobs/submit', {
      headers: { 'X-Requested-With': 'XMLHttpRequest', Origin: url },
      data: { operation: 'import', paths: [[name]], destination: ['archive'] },
    });
    assert.equal(response.status(), 202);
  }
  // Include a slow job without relying on a specific disk throughput.
  await page.route('**/api/jobs/list', async (route) => {
    const response = await route.fetch();
    const rows = await response.json();
    rows.push({ id: 'active', status: 'running', progress: 45, created: Date.now(),
      label: '复制 · volume.cbz', message: '45 MiB / 100 MiB · 5 MiB/s · 当前传输剩余约 11 秒' });
    await route.fulfill({ response, json: rows });
  });
  await button(page.locator('aside'), '后台任务').click();
  const tasks = page.locator('.tasks');
  await tasks.getByText('目标有同名项目，未覆盖').nth(1).waitFor();
  await tasks.getByText('/one.txt → /archive/one.txt').waitFor();
  assert.equal(await tasks.locator('article').first().getAttribute('data-state'), 'running');
  assert.equal(await tasks.locator('progress').getAttribute('value'), '45');
  await tasks.getByText(/剩余约 11 秒/).waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  assert.ok(await tasks.evaluate((el) => el.scrollWidth <= el.clientWidth));
  await tasks.getByRole('button', { name: /^失败/ }).click();
  assert.equal(await tasks.locator('article').count(), 2);
  rmSync(join(root, 'archive', 'one.txt'));
  writeFileSync(join(root, 'two.txt'), 'changed source');
  await tasks.getByLabel('全选可重试任务').check();
  page.once('dialog', (dialog) => dialog.accept());
  await button(tasks, '重试所选 (2)').click();
  await tasks.getByText('已重新提交 1 个任务').waitFor();
  await tasks.locator('[role="alert"]').filter({hasText: 'two.txt'}).waitFor();
  await tasks.getByRole('button', { name: /^全部/ }).click();
  await tasks.getByRole('button', { name: '已完成 · 2' }).click();
  assert.equal(await tasks.locator('[data-state="done"].task').count(), 0);
  page.once('dialog', (dialog) => dialog.accept());
  await button(tasks, '清除已完成').click();
  await tasks.getByText('已清除 2 条完成记录').waitFor();
  await tasks.locator('.done-toggle').waitFor({state:'hidden'});
  assert.equal(await tasks.locator('article').count(), 3);
  assert.equal(readFileSync(join(root, 'archive', 'one.txt'), 'utf8'), 'one.txt');
  assert.equal(readFileSync(join(root, 'archive', 'two.txt'), 'utf8'), 'existing');
  assert.deepEqual(errors, []);
});

test('MCP settings save service controls and manage one-time tokens', { timeout: 35000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'files-mcp-'));
  const cleanup = [];
  t.after(async () => {
    try {
      for (const stop of cleanup.reverse()) await stop();
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
  const resources = { after: (fn) => cleanup.push(fn) };
  const fixture = sourceServer(resources, dir);
  const { url } = await start(resources, dir, fixture);
  const executablePath =
    process.env.CHROMIUM_PATH || execFileSync('which', ['chromium'], { encoding: 'utf8' }).trim();
  const browser = await chromium.launch({ executablePath, headless: true });
  resources.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1366, height: 860 } });
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on('pageerror', (error) => errors.push(error.message));
  await page.goto(url);
  const password = randomBytes(18).toString('hex');
  await page.locator('[name=user]').fill('owner');
  for (const name of ['password', 'confirm'])
    await page.locator('[name=' + name + ']').fill(password);
  await button(page, '创建管理员并进入').click();

  await button(page.locator('aside'), 'MCP 服务').click();
  const settings = page.locator('.mcp-settings');
  await settings.getByText('已停用', { exact: true }).waitFor();
  assert.equal(await settings.getByRole('switch', { name: '启用 MCP 服务' }).isChecked(), false);
  assert.equal(await page.request.get(url + '/mcp').then((res) => res.status()), 404);
  await settings.getByRole('switch', { name: '启用 MCP 服务' }).check();
  await settings.getByRole('switch', { name: /允许写入/ }).check();
  await settings.getByLabel(/目录白名单/).fill('Team');
  await settings.getByLabel(/允许的 Origin/).fill('https://agent.example.test');
  await button(settings, '保存 MCP 设置').click();
  await settings.getByText('MCP 设置已保存', { exact: true }).waitFor();
  await page.reload();
  await settings.getByText('已启用', { exact: true }).waitFor();
  assert.ok(await settings.getByRole('switch', { name: '启用 MCP 服务' }).isChecked());
  assert.ok(await settings.getByRole('switch', { name: /允许写入/ }).isChecked());
  assert.equal(await settings.getByRole('switch', { name: /允许移入回收站/ }).isChecked(), false);
  assert.equal(await settings.getByLabel(/目录白名单/).inputValue(), 'Team');
  assert.equal(await settings.getByLabel(/允许的 Origin/).inputValue(), 'https://agent.example.test');
  await settings.getByText(url + '/mcp', { exact: true }).waitFor();

  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await button(settings, '复制端点').click();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), url + '/mcp');
  await button(settings, '复制 Codex 配置').click();
  assert.match(await page.evaluate(() => navigator.clipboard.readText()), /\[mcp_servers\.files\]/);
  await settings.getByLabel('令牌名称').fill('Browser client');
  await settings.getByLabel('有效天数').fill('7');
  await button(settings, '创建令牌').click();
  const dialog = page.getByRole('dialog', { name: 'MCP 令牌已创建' });
  const token = await dialog.getByLabel('MCP 令牌明文').inputValue();
  assert.match(token, /^files_mcp_/);
  await button(dialog, '复制令牌').click();
  assert.equal(await page.evaluate(() => navigator.clipboard.readText()), token);
  await button(dialog, '关闭').click();
  assert.equal(await dialog.count(), 0);
  await settings.getByText('Browser client', { exact: true }).waitFor();
  const tools = () => page.request.post(url + '/mcp', {
    headers: { Authorization: 'Bearer ' + token, Accept: 'application/json, text/event-stream' },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/list' },
  });
  const authorized = await tools();
  assert.equal(authorized.status(), 200);
  assert.equal(authorized.headers()['mcp-session-id'], undefined);
  assert.match(await authorized.text(), /write_file/);
  await button(settings, '撤销 Browser client').click();
  await settings.getByText('令牌已撤销', { exact: true }).waitFor();
  assert.equal((await tools()).status(), 401);
  await page.reload();
  await settings.getByText('暂无 MCP 令牌。', { exact: true }).waitFor();
  assert.deepEqual(errors, []);
});

test('SDK v2 path picker, isolated custom view and schedule controls', { timeout: 45000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'files-browser-sdk-'));
  const cleanup = [];
  t.after(async () => {
    try {
      for (const stop of cleanup.reverse()) await stop();
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
  const resources = { after: (fn) => cleanup.push(fn) };
  const fixture = sourceServer(resources, dir);
  fixture.sdkV2 = true;
  const { url, origin } = await start(resources, dir, fixture);
  const executablePath =
    process.env.CHROMIUM_PATH || execFileSync('which', ['chromium'], { encoding: 'utf8' }).trim();
  const browser = await chromium.launch({ executablePath, headless: true });
  resources.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 1366, height: 860 }, locale: 'zh-CN' });
  page.setDefaultTimeout(8000);
  const click = (name, scope = page) => button(scope, name).click();
  const modal = page.getByRole('dialog');
  const password = randomBytes(18).toString('hex');
  await page.goto(url);
  await page.locator('[name=user]').fill('owner');
  for (const name of ['password', 'confirm']) await page.locator('[name=' + name + ']').fill(password);
  await click('创建管理员并进入');
  await click('插件');
  await page.getByRole('tab', { name: '来源' }).click();
  await page.locator('input[placeholder*="owner"]').fill(origin + '/source/catalog.json');
  await click('添加来源');
  await page.getByText('3 个插件', { exact: false }).waitFor();
  await page.getByRole('tab', { name: '插件市场' }).click();
  await click('安装', page.locator('.market-card').filter({ hasText: '导出测试插件' }));
  await modal.getByText('在隔离视图中运行插件 HTML 和脚本').waitFor();
  await modal.getByText('允许管理员单独启用定时任务').waitFor();
  await click('下载并安装', modal);
  await modal.waitFor({ state: 'hidden' });

  await page.getByRole('tab', { name: /已安装/ }).click();
  await click('设置', page.locator('.installed-card').filter({ hasText: '导出测试插件' }));
  const schedule = page.getByRole('form', { name: '每日检查' });
  const enabled = schedule.getByRole('checkbox', { name: '启用定时任务' });
  const cron = schedule.getByRole('textbox', { name: /Cron/ });
  await enabled.waitFor();
  assert.equal(await enabled.isChecked(), false);
  assert.equal(await cron.inputValue(), '0 0 * * *');
  await enabled.check();
  await cron.fill('5 1 * * *');
  await click('保存定时设置', schedule);
  await schedule.getByText('已保存').waitFor();
  await page.reload();
  await enabled.waitFor();
  assert.equal(await enabled.isChecked(), true);
  assert.equal(await cron.inputValue(), '5 1 * * *');
  await click('立即试跑一次', schedule);
  await schedule.getByText('试跑完成').waitFor();

  await click('本地文件', page.locator('aside'));
  await click('查看定时结果');
  await modal.getByText('daily', { exact: true }).waitFor();
  await page.keyboard.press('Escape');

  await click('打开导出向导');
  await click('选择目标位置', modal);
  await click('返回向导', modal);
  await click('选择目标位置', modal);
  await click('Team', modal);
  await modal.getByText('note.txt', { exact: true }).waitFor();
  assert.equal(await modal.getByRole('checkbox', { name: '选择 note.txt' }).count(), 0);
  await modal.getByRole('checkbox', { name: '选择当前目录' }).check();
  await click('确认目标', modal);

  const shell = modal.locator('iframe[title="自定义路径预览"]');
  const inner = shell.contentFrame().locator('iframe[title="自定义路径预览"]');
  assert.equal(await shell.getAttribute('sandbox'), 'allow-scripts');
  assert.equal(await inner.getAttribute('sandbox'), 'allow-scripts');
  assert.equal(await inner.getAttribute('referrerpolicy'), 'no-referrer');
  assert.match(await inner.getAttribute('srcdoc'), /default-src 'none'/);
  const custom = inner.contentFrame();
  await custom.getByText('Team', { exact: true }).waitFor();
  const isolation = await custom.locator('body').evaluate(async (_, host) => {
    let parentAccess = true;
    try { void top.document.body; } catch { parentAccess = false; }
    let networkAccess = true;
    try { await fetch(host + '/healthz'); } catch { networkAccess = false; }
    return { origin: window.origin, parentAccess, networkAccess };
  }, url);
  assert.deepEqual(isolation, { origin: 'null', parentAccess: false, networkAccess: false });
  await click('返回上一步', modal);
  await modal.getByRole('checkbox', { name: '选择 Team', exact: true }).check();
  await click('确认目标', modal);
  await click('应用路径', custom);
  await modal.getByText('已应用 Team', { exact: true }).waitFor();
  const closed = page.waitForResponse((response) =>
    response.url().endsWith('/plugins/session-close') && response.status() === 204,
  );
  await page.keyboard.press('Escape');
  await closed;

  fixture.version = '1.0.1';
  await click('插件');
  await page.getByRole('tab', { name: /已安装/ }).click();
  await click('检查更新');
  const installed = page.locator('.installed-card').filter({ hasText: '导出测试插件' });
  await click('更新至 1.0.1', installed);
  await click('确认更新', modal);
  await modal.waitFor({ state: 'hidden' });
  await click('设置', installed);
  await enabled.waitFor();
  assert.equal(await enabled.isChecked(), false);
  assert.equal(await cron.inputValue(), '0 0 * * *');
});
