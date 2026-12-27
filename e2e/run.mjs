// Runner: node e2e/run.mjs [moduleFilter ...]
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { launchBrowser, createSuite, writeReports, ensureFixtures, E2E_ROOT } from './lib.mjs';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const filters = process.argv.slice(2).filter((a) => !a.startsWith('-'));
const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
const reportDir = path.join(E2E_ROOT, 'reports', stamp);
fs.mkdirSync(reportDir, { recursive: true });
ensureFixtures();

const moduleFiles = fs.readdirSync(path.join(__dirname, 'modules'))
  .filter((f) => f.endsWith('.mjs'))
  .sort()
  .filter((f) => filters.length === 0 || filters.some((x) => f.includes(x)));

const browser = await launchBrowser();
const allResults = [];
const shared = {};
for (const file of moduleFiles) {
  const mod = await import(pathToFileURL(path.join(__dirname, 'modules', file)).href);
  const name = file.replace(/^\d+-/, '').replace(/\.mjs$/, '');
  const suite = createSuite(name, reportDir);
  await mod.default(suite, shared);
  console.log(`\n===== module: ${name} (${file}) =====`);
  try {
    const results = await suite.run(browser, shared);
    allResults.push(...results);
  } catch (e) {
    console.error(`module crashed: ${name}:`, e);
    allResults.push({ module: name, name: '<module crashed>', ok: false, ms: 0, error: String(e?.stack || e), issues: [], unexpected: [], shots: [] });
  }
}
await browser.close().catch(() => {});
writeReports(reportDir, allResults);
const pass = allResults.filter((r) => r.ok).length;
console.log(`\nSUMMARY: ${pass}/${allResults.length} passed. report: ${path.join(reportDir, 'report.md')}`);
process.exitCode = pass === allResults.length ? 0 : 1;
