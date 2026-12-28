// Who made a call in the main process: project code, or a tool or library on its own account.
const path = require('node:path');
const { callerFiles, NODE_MODULES } = require('./hooks-common.cjs');
const adapter = require('./vitest-worker.cjs');

const STACK_DEPTH = 40;

const TOOLING = /^(?:vite|vitest|vite-node|rollup|rolldown|esbuild|tsconfck|postcss-load-config|lilconfig|@vitest\/.+|@rollup\/.+|@rolldown\/.+|@esbuild\/.+)$/;

// Libraries that only start a process or a request for their caller.
const RUNNERS = /^(?:execa|cross-spawn|tinyexec|nano-spawn|tinyspawn|zx|shelljs|node-fetch|cross-fetch|undici|axios|got|ky|ofetch|follow-redirects)$/;

function packageOf(file) {
  const at = file.lastIndexOf(NODE_MODULES);
  if (at === -1) return '';
  const parts = file.slice(at + NODE_MODULES.length).split(path.sep);
  return parts[0].startsWith('@') ? `${parts[0]}/${parts[1]}` : parts[0];
}

// calledByProject walks up the stack to the first frame that decides: project code, or a
// package that acts on its own. `through` names the packages that merely pass a call on.
function calledByProject(through) {
  for (const file of callerFiles(STACK_DEPTH)) {
    if (adapter.isBundledConfig(file)) return true;
    const pkg = packageOf(file);
    if (!pkg) return true;
    if (TOOLING.test(pkg) || !through(pkg)) return false;
  }
  return false;
}

// While Vitest resolves projects given as paths, their plugins' config hooks run unwrapped:
// whatever an installed package reads then counts, unless it is Vite's or Vitest's own.
function calledByPlugin() {
  const [file] = callerFiles(STACK_DEPTH);
  const pkg = file ? packageOf(file) : '';
  return Boolean(pkg) && !TOOLING.test(pkg);
}

const isRunner = (pkg) => RUNNERS.test(pkg);

const anyLibrary = () => true;

module.exports = { calledByProject, calledByPlugin, isRunner, anyLibrary };
