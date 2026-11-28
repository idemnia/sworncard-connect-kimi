#!/usr/bin/env node
/**
 * Native Kimi plugin-manager acceptance. This deliberately creates and removes
 * its own profile: it never reads KIMI_CODE_HOME, a caller profile, provider
 * credentials, a PAT, or a normal user's Kimi files.
 *
 * KIMI_BINARY=/absolute/path/to/kimi node test/kimi-install-acceptance.mjs
 * KIMI_PLUGIN_SOURCE=https://github.com/idemnia/sworncard-connect-kimi/releases/tag/vX ... # post-publish
 */
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { access, mkdtemp, mkdir, readFile, realpath, rm, stat } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { spawn } from 'node:child_process';

const pluginId = 'sworncard-connect';
const skillName = 'sworncard-connect:sworncard-setup';
const repositoryRoot = dirname(import.meta.dirname);
const kimi = process.env.KIMI_BINARY;
const manifest = JSON.parse(await readFile(join(repositoryRoot, 'kimi.plugin.json'), 'utf8'));
const source = process.env.KIMI_PLUGIN_SOURCE || repositoryRoot;
if (!kimi) throw Error('KIMI_BINARY is required');
if (process.env.KIMI_PLUGIN_SOURCE) {
  assert.equal(source, `https://github.com/idemnia/sworncard-connect-kimi/releases/tag/v${manifest.version}`, 'KIMI_PLUGIN_SOURCE must be the pinned README release URL');
}

async function file(path) { await access(path); return (await stat(path)).isFile(); }
async function sha256(path) { return createHash('sha256').update(await readFile(path)).digest('hex'); }
async function unusedPort() {
  const listener = createServer();
  await new Promise((resolvePromise, reject) => listener.once('error', reject).listen(0, '127.0.0.1', resolvePromise));
  const { port } = listener.address(); await new Promise(resolvePromise => listener.close(resolvePromise)); return port;
}
function terminate(child) {
  if (child.exitCode !== null || child.signalCode !== null) return;
  child.kill('SIGTERM');
  const timer = setTimeout(() => child.kill('SIGKILL'), 2_000);
  child.once('exit', () => clearTimeout(timer));
}
async function start(home, workspace, sandbox) {
  const port = await unusedPort();
  const child = spawn(kimi, ['web', '--json', '--port', String(port), '--no-open', '--log-level', 'error'], {
    cwd: workspace,
    // Do not inherit Kimi, provider, or authentication environment variables.
    env: { PATH: process.env.PATH || '', HOME: sandbox, KIMI_CODE_HOME: home, TMPDIR: join(sandbox, 'tmp') },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  child.stdout.setEncoding('utf8'); child.stderr.resume();
  let partial = '';
  const ready = await new Promise((resolvePromise, reject) => {
    let settled = false;
    const finish = (fn, value) => { if (!settled) { settled = true; clearTimeout(timer); fn(value); } };
    const timer = setTimeout(() => { terminate(child); finish(reject, Error('Kimi web did not become ready within 30 seconds')); }, 30_000);
    child.stdout.on('data', chunk => {
      partial += chunk;
      const lines = partial.split(/\r?\n/); partial = lines.pop();
      for (const line of lines) {
        try {
          const value = JSON.parse(line);
          if (typeof value.origin === 'string' && typeof value.token === 'string') finish(resolvePromise, value);
        } catch { /* Ignore non-readiness output; never echo it because it may contain a bearer token. */ }
      }
    });
    child.once('error', () => { terminate(child); finish(reject, Error('Kimi web failed to start')); });
    child.once('exit', () => finish(reject, Error('Kimi web exited before readiness')));
  });
  assert.match(ready.origin, /^http:\/\/127\.0\.0\.1:\d+$/); assert.ok(ready.token.length > 20);
  const call = async (path, options = {}) => {
    const response = await fetch(ready.origin + path, { ...options, headers: { Authorization: `Bearer ${ready.token}`, ...(options.headers || {}) } });
    const body = await response.json();
    assert.equal(response.status, 200, `${path} returned HTTP ${response.status}`); assert.equal(body.code, 0, `${path} returned Kimi error ${body.code}`);
    return body.data;
  };
  return { child, call };
}
async function stop(server) {
  try { await server.call('/api/v1/shutdown', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{}' }); } catch {}
  await new Promise(resolvePromise => {
    if (server.child.exitCode !== null || server.child.signalCode !== null) return resolvePromise();
    const timer = setTimeout(() => { terminate(server.child); resolvePromise(); }, 5_000);
    server.child.once('exit', () => { clearTimeout(timer); resolvePromise(); });
  });
}

const sandbox = await mkdtemp(join(tmpdir(), 'sworncard-kimi-plugin-'));
const home = join(sandbox, 'home');
const workspace = join(sandbox, 'workspace');
let server;
try {
  const helpers = ['skills/sworncard-setup/scripts/setup-macos.rb', 'skills/sworncard-setup/scripts/SwornCardKimiSetup.exe'];
  for (const name of ['kimi.plugin.json', 'skills/sworncard-setup/SKILL.md', ...helpers]) assert.ok(await file(join(repositoryRoot, name)), `missing ${name}`);
  await mkdir(home, { recursive: true, mode: 0o700 }); await mkdir(workspace, { recursive: true, mode: 0o700 }); await mkdir(join(sandbox, 'tmp'), { mode: 0o700 });
  server = await start(home, workspace, sandbox);
  const installed = await server.call('/api/v1/plugins', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ source }) });
  assert.deepEqual({ id: installed.id, enabled: installed.enabled, state: installed.state, skills: installed.skill_count }, { id: pluginId, enabled: true, state: 'ok', skills: 1 });
  assert.ok((await server.call('/api/v1/plugins')).plugins.some(plugin => plugin.id === pluginId && plugin.enabled));
  await stop(server); server = null;
  const managedSkill = join(home, 'plugins', 'managed', pluginId, 'skills', 'sworncard-setup');
  assert.ok((await realpath(managedSkill)).startsWith(await realpath(home)), 'managed skill escaped the test sandbox');
  assert.equal(await sha256(join(managedSkill, 'SKILL.md')), await sha256(join(repositoryRoot, 'skills/sworncard-setup/SKILL.md')));
  for (const name of helpers) assert.equal(await sha256(join(home, 'plugins', 'managed', pluginId, name)), await sha256(join(repositoryRoot, name)), `managed ${name} differs from repository`);
  server = await start(home, workspace, sandbox);
  const fresh = await server.call('/api/v1/sessions', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ workspace_root: workspace, title: 'plugin-install-acceptance' }) });
  const skill = (await server.call(`/api/v1/sessions/${fresh.id}/skills`)).skills.find(value => value.name === skillName);
  assert.ok(skill, 'fresh Kimi session did not register the plugin skill'); assert.equal(skill.source, 'extra');
  assert.equal(await realpath(skill.path), await realpath(join(managedSkill, 'SKILL.md')));
  console.log(JSON.stringify({ accepted: true, pluginId, skill: skill.name, installSource: process.env.KIMI_PLUGIN_SOURCE ? 'pinned-release-url' : 'local-root', externalProviders: false }));
} finally {
  if (server) await stop(server);
  await rm(sandbox, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
}
