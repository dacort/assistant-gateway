// Checks the docs site against the code, so drift fails CI instead of
// waiting for a reader to hit it:
//   1. every environment variable the gateway reads is documented on the
//      Configuration page;
//   2. every gateway path the docs mention still exists in the code;
//   3. with --base <ref>, warns (without failing) when a change touches
//      user-facing code but nothing under site/.
// Screenshots are checked separately by e2e/screenshots, which waits for the
// text the docs cite before capturing.
import { execFileSync } from 'node:child_process';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import path from 'node:path';

const root = path.resolve(import.meta.dirname, '..', '..');
const docsDir = path.join(root, 'site', 'src', 'pages', 'docs');

// Read by the code but deliberately not on the Configuration page.
const UNDOCUMENTED_ENV = new Set([
  'FAKE_UPSTREAM_URL', // e2e only; the gateway logs a warning when it's set
  'GATEWAY_THEME_DEV', // live reload for theme authors, covered by docs/themes.md
]);

function walk(dir, keep, out = []) {
  for (const name of readdirSync(dir)) {
    if (name === 'node_modules' || name.startsWith('.')) continue;
    const p = path.join(dir, name);
    if (statSync(p).isDirectory()) walk(p, keep, out);
    else if (keep(p)) out.push(p);
  }
  return out;
}

const goFiles = walk(root, (p) => p.endsWith('.go') && !p.endsWith('_test.go') && !p.includes(`${path.sep}e2e${path.sep}`) && !p.includes(`${path.sep}spikes${path.sep}`));
const goSource = goFiles.map((f) => readFileSync(f, 'utf8')).join('\n');
const docs = walk(docsDir, (p) => p.endsWith('.md')).map((f) => ({ file: path.relative(root, f), text: readFileSync(f, 'utf8') }));
const errors = [];

// 1. Environment variables.
const config = readFileSync(path.join(docsDir, 'configuration.md'), 'utf8');
const envVars = new Set([...goSource.matchAll(/\b(?:Getenv|env)\("([A-Z][A-Z0-9_]+)"/g)].map((m) => m[1]));
for (const v of [...envVars].sort()) {
  if (!UNDOCUMENTED_ENV.has(v) && !config.includes('`' + v + '`')) {
    errors.push(`configuration.md doesn't document ${v}, which the gateway reads`);
  }
}

// 2. Gateway paths mentioned in the docs.
const PATH = /(?<![\w.:/-])\/(account|admin|login|logout|setup|invite|privacy|terms|healthz|authorize|token|register|mcp|\.well-known)(\/[\w.{}-]+)*/g;
for (const { file, text } of docs) {
  for (const m of text.matchAll(PATH)) {
    const p = m[0];
    const last = p.split('/').pop();
    // Registered either as a literal path or built from a name ("GET /"+page).
    if (!goSource.includes('"' + p) && !goSource.includes(' ' + p + '"') && !goSource.includes('"' + last + '"')) {
      errors.push(`${file} mentions ${p}, which isn't registered in the code`);
    }
  }
}

// 3. Changes to user-facing code without a docs change.
const baseIdx = process.argv.indexOf('--base');
if (baseIdx > 0) {
  const base = process.argv[baseIdx + 1];
  const changed = execFileSync('git', ['diff', '--name-only', `${base}...HEAD`], { cwd: root, encoding: 'utf8' }).split('\n').filter(Boolean);
  const userFacing = changed.filter((f) =>
    /^(internal\/web\/themes\/|internal\/google\/services\.go|policy\.yaml|\.env\.example|compose\.yaml|fly\.toml|docs\/|README\.md)/.test(f) ||
    (f === 'main.go'));
  if (userFacing.length && !changed.some((f) => f.startsWith('site/'))) {
    console.log(`::warning title=Docs site not updated::This change touches ${userFacing.join(', ')} but nothing under site/. If it changes setup, labels, env vars or routes, update site/src/pages/docs and run \`npm run screenshots\` in site/.`);
  }
}

if (errors.length) {
  for (const e of errors) console.log(`::error::${e}`);
  process.exit(1);
}
console.log(`docs check: ${envVars.size} env vars and ${docs.length} pages OK`);
