// Build and run a generated app using the actual template, server and API.
const assert = require('node:assert/strict');
const { execFileSync, spawn } = require('node:child_process');
const { once } = require('node:events');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { assertSecurityHeaders } = require('./test-web-app-headers.cjs');

const root = path.join(__dirname, '..');
const work = fs.mkdtempSync(path.join(os.tmpdir(), 'runtm-web-smoke-'));
const children = [];

async function freePort() {
  const server = net.createServer();
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const port = server.address().port;
  await new Promise((resolve) => server.close(resolve));
  return port;
}

function run(command, args, cwd, env) {
  execFileSync(command, args, { cwd, env, stdio: 'inherit', timeout: 600_000 });
}

function start(command, args, cwd, env) {
  const child = spawn(command, args, { cwd, env, stdio: 'inherit' });
  const exited = new Promise((resolve) => {
    child.once('error', resolve);
    child.once('exit', resolve);
  });
  children.push({ child, exited });
  return child;
}

async function ready(url, child) {
  for (let attempt = 0; attempt < 60; attempt++) {
    assert.equal(
      child.exitCode,
      null,
      `Server exited before ${url} became ready`,
    );
    assert.ok(child.pid, 'Server failed to spawn');
    try {
      if ((await fetch(url, { signal: AbortSignal.timeout(1000) })).ok) return;
    } catch {
      /* Retry while the server starts. */
    }
    await delay(500);
  }
  throw new Error(`Server did not become ready: ${url}`);
}

async function smoke() {
  run(
    process.execPath,
    [path.join(__dirname, 'test-web-app-headers.cjs')],
    root,
    process.env,
  );
  const frontend = path.join(work, 'app/frontend');
  const backend = path.join(work, 'app/backend');
  fs.cpSync(path.join(root, 'templates/web-app'), path.join(work, 'app'), {
    recursive: true,
  });
  fs.cpSync(
    path.join(root, 'tests/fixtures/web-app'),
    path.join(frontend, 'lib'),
    { recursive: true },
  );
  const backendPort = await freePort();
  const frontendPort = await freePort();
  const env = {
    ...process.env,
    BACKEND_URL: `http://127.0.0.1:${backendPort}`,
    NEXT_TELEMETRY_DISABLED: '1',
    AUTH_SECRET: 'deployment-smoke-only-secret-not-for-production',
    AUTH_DATABASE_PATH: path.join(work, 'auth.db'),
    BETTER_AUTH_URL: `http://127.0.0.1:${frontendPort}`,
    RUNTM_FEATURES_DATABASE: 'false',
    RUNTM_FEATURES_AUTH: 'false',
  };
  run('python3', ['-m', 'venv', path.join(work, 'venv')], work, env);
  const python = path.join(work, 'venv/bin/python');
  run(
    python,
    ['-m', 'pip', 'install', '--disable-pip-version-check', backend],
    work,
    env,
  );
  const manifest = JSON.parse(
    fs.readFileSync(path.join(frontend, 'package.json'), 'utf8'),
  );
  // Exercise the advertised minimum, not just a newer patch selected by the caret range.
  run(
    'npm',
    [
      'install',
      '--no-save',
      '--no-audit',
      '--no-fund',
      `next@${manifest.dependencies.next.replace(/^[~^]/, '')}`,
      `eslint-config-next@${manifest.devDependencies['eslint-config-next'].replace(/^[~^]/, '')}`,
    ],
    frontend,
    env,
  );
  run('npm', ['run', 'build'], frontend, env);

  // Isolate the deployable output: it must not fall back to the build's node_modules.
  const runtime = path.join(work, 'runtime');
  fs.cpSync(path.join(frontend, '.next/standalone'), runtime, {
    recursive: true,
  });
  fs.cpSync(
    path.join(frontend, '.next/static'),
    path.join(runtime, '.next/static'),
    { recursive: true },
  );
  fs.cpSync(path.join(frontend, 'public'), path.join(runtime, 'public'), {
    recursive: true,
  });
  const api = start(
    python,
    [
      '-m',
      'uvicorn',
      'app.main:app',
      '--host',
      '127.0.0.1',
      '--port',
      String(backendPort),
    ],
    backend,
    env,
  );
  await ready(`${env.BACKEND_URL}/health`, api);
  const web = start(process.execPath, ['server.js'], runtime, {
    ...env,
    NODE_ENV: 'production',
    HOSTNAME: '127.0.0.1',
    PORT: String(frontendPort),
  });
  const origin = `http://127.0.0.1:${frontendPort}`;
  await ready(`${origin}/health`, web);
  const request = (route, options = {}) =>
    fetch(new URL(route, origin), {
      ...options,
      signal: AbortSignal.timeout(10_000),
    });
  const page = await request('/');
  assert.equal(page.status, 200);
  assertSecurityHeaders(page.headers);
  const html = await page.text();
  assert.match(html, /Build fullstack apps/);
  const asset = html.match(/src="([^"\s]+\.js[^"\s]*)"/);
  assert.ok(asset, 'Page must reference a client bundle');
  const bundle = await request(asset[1].replaceAll('&amp;', '&'));
  assert.equal(bundle.status, 200);
  assert.match(bundle.headers.get('content-type'), /javascript/);
  const health = await request('/health');
  assert.equal(health.status, 200);
  assert.equal((await health.json()).status, 'healthy');
  const created = await request('/api/v1/items', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ title: 'Deployment smoke item' }),
  });
  assert.equal(created.status, 201);
  const item = await created.json();
  const listed = await request('/api/v1/items');
  assert.equal(listed.status, 200);
  assert.ok((await listed.json()).items.some(({ id }) => id === item.id));
  console.log(
    'PASS: standalone page, client asset, health proxy, API create/list and security headers',
  );
}

smoke()
  .catch((error) => {
    console.error(error);
    process.exitCode = 1;
  })
  .finally(async () => {
    for (const { child, exited } of children.reverse()) {
      child.kill('SIGTERM');
      await Promise.race([exited, delay(3000)]);
      if (child.exitCode === null && child.signalCode === null)
        child.kill('SIGKILL');
      await exited;
    }
    fs.rmSync(work, { recursive: true, force: true });
  });
