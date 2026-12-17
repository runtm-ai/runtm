const assert = require('node:assert/strict');
const path = require('node:path');

function assertSecurityHeaders(headers) {
  const policy = headers.get('content-security-policy');
  assert.ok(policy, 'Content-Security-Policy must be present');
  const directives = policy.split(';').map((part) => part.trim());
  for (const directive of [
    "default-src 'self'",
    "object-src 'none'",
    "base-uri 'self'",
    "form-action 'self'",
    'frame-ancestors *',
  ]) {
    assert.ok(
      directives.includes(directive),
      `Missing CSP directive: ${directive}`,
    );
  }
  assert.equal(headers.get('x-content-type-options'), 'nosniff');
  assert.equal(
    headers.get('referrer-policy'),
    'strict-origin-when-cross-origin',
  );
  assert.equal(
    headers.get('permissions-policy'),
    'camera=(), microphone=(), geolocation=()',
  );
  assert.equal(headers.get('x-powered-by'), null);
}

async function testConfig(root) {
  const config = require(
    path.resolve(root, 'templates/web-app/frontend/next.config.js'),
  );
  assert.equal(
    typeof config.headers,
    'function',
    'The template must configure security headers',
  );
  const rule = (await config.headers()).find(
    ({ source }) => source === '/:path*',
  );
  assert.ok(rule, 'Security headers must cover every route');
  assertSecurityHeaders(
    new Headers(rule.headers.map(({ key, value }) => [key, value])),
  );
  assert.equal(config.poweredByHeader, false);
  console.log('PASS: web-app security header regression');
}

module.exports = { assertSecurityHeaders };
if (require.main === module) {
  testConfig(process.argv[2] || path.join(__dirname, '..')).catch((error) => {
    console.error(error);
    process.exitCode = 1;
  });
}
