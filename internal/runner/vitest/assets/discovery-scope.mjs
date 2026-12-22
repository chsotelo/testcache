// Prints where Vitest looks for test files: its root and, for every project, the root, dir
// and include patterns. tc reads them to know which new file can change the test list.
import { pathToFileURL } from 'node:url';

const MARKER = 'testcache-scope:';
const input = JSON.parse(process.env.TESTCACHE_SCOPE_INPUT);
const { createVitest } = await import(pathToFileURL(input.nodeEntry).href);

const options = { root: input.root, mode: input.mode, watch: false, run: true };
for (const key of ['config', 'dir', 'configLoader']) {
  if (input[key]) options[key] = input[key];
}
const vitest = await createVitest('test', options);

const list = (value) => (Array.isArray(value) ? value : value ? [value] : []).map(String);
const label = (name) => (typeof name === 'string' ? name : name?.label || '');
const projects = vitest.projects.map((project) => {
  const config = project.config;
  return {
    name: label(config.name),
    root: config.root,
    dir: config.dir || '',
    include: list(config.include),
    includeSource: list(config.includeSource),
    typecheck: config.typecheck?.enabled ? list(config.typecheck.include) : [],
  };
});
const projectGlobs = list(vitest.config.projects ?? vitest.config.workspace).filter((p) => typeof p === 'string');
process.stdout.write(`\n${MARKER}${JSON.stringify({ root: vitest.config.root, projects, projectGlobs })}\n`);
await vitest.close();
process.exit(0);
