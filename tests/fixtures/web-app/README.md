# Generated web-app smoke fixture

`node scripts/smoke-web-app.cjs` copies the real web-app template into a temporary
project, supplies the `lib/` modules that an application normally scaffolds, and
builds it without changing its pages or Next config. It installs the minimum
Next.js and matching ESLint version declared in the template, so a newer patch
selected by the caret range cannot hide a broken baseline. These modules
use real Better Auth, SQLite, Zustand and the template's server actions; they do
not mock the server or API. The runner installs dependencies in the temporary
project and removes it and both child servers on completion.

Requires Node.js 22, npm, Python 3 with venv support, and native build tools for
better-sqlite3. The existing CLI CI job runs it through
`packages/cli/tests/test_web_app_deployment.py`; missing build tools fail the test. The test starts an isolated copy of the
standalone output plus the template's FastAPI backend on temporary ports, then
checks the page, client asset, proxied health, item creation/listing, and the page response headers. The JSON health/API routes
are external rewrites; their upstream headers are not frontend document policy.
This checks a scaffolded app, not whether the raw template has a complete `lib/`.

The quick security regression check needs only Node:

```sh
node scripts/test-web-app-headers.cjs
# Point the same test at a checkout before the remediation to verify it fails:
node scripts/test-web-app-headers.cjs /path/to/base-checkout
```
