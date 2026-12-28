# Development

Needs Go 1.26+ and Node. The module uses the standard library only.

## Tests

Fixtures are real Vitest projects in `testdata/`. Install each one once:

| Directory | Vitest |
| --- | --- |
| `fixture-vitest3` | 3.2.7 |
| `fixture-vitest` (default) | 4.1.11 |
| `fixture-vitest5` | 5.1.1 |

```sh
for dir in fixture-vitest3 fixture-vitest fixture-vitest5; do (cd "testdata/$dir" && npm ci); done
TC_TEST_FIXTURE=fixture-vitest3 go test ./...
(cd internal/runner/vitest/assets && npm ci && npm test)
```

The end-to-end tests live in `cmd/tc` and `internal/runner/vitest`. They start Vitest and are slow. Run the ones you need with `go test -run`.

## The scripts inside a run

`internal/runner/vitest/assets` holds what tc writes into the cache and Vitest loads. `assets.go` lists every embedded file; the unit tests (`*.test.mjs`) are not embedded. Workers load their hooks from `worker-bundle.cjs`, which `worker_bundle.go` puts together from the modules below: add a new worker module to `workerParts`.

| Files | Run in | Job |
| --- | --- | --- |
| `wrapper.config.mjs`, `config-*.mjs`, `project-attach.mjs` | main process | the Vitest config of a run |
| `analysis*.mjs` | main process | facts read from module sources |
| `tc-reporter.mjs`, `report-*.mjs` | main process | the run report |
| `main-*.cjs` | main process | what the main process reads, spawns and connects to |
| `coverage-setup.mjs`, `tc-preload.cjs`, `worker-*.cjs` | workers | the record of each test file |
| `hooks-*.cjs` | both | fs, env, process and network hooks |
| `vitest-main.mjs`, `vitest-worker.cjs` | both | the adapters to Vitest and Vite internals |

## Vitest and Vite internals

Everything that depends on an internal goes through `vitest-main.mjs` (ESM, main process) or `vitest-worker.cjs` (CommonJS, workers and the main-process hooks). Add new uses there and a row here. When a shape is missing, the adapter names a capability: `tc cannot read Vitest internals it needs (capability: <name>)`.

The majors are those of the fixtures: 3.2 (Vite 7), 4.1 and 5.1 (Vite 8).

### Main process (`vitest-main.mjs`)

| tc relies on | 3 | 4 | 5 | When it is gone |
| --- | --- | --- | --- | --- |
| `vitest.config`, `vitest.projects`, `vitest.vite.config` | yes | yes | yes | run not cached: `vitest-state` |
| `parseSync` or `parseAstAsync` exported by `vite` | yes | yes | yes | run not cached: `vite-parser` |
| resolved `project.config.pool` and `.include` | yes | yes | yes | project not cached: `resolved-config` |
| `project.vite.config` (`envDir`, `mode`, `configFile`, `plugins`) | yes | yes | yes | project not cached: `project-vite-config` |
| `globTestFiles` on the project prototype, patched to run only the named files | yes | yes | yes | project not cached: `glob-test-files` (every file of it runs) |
| `server.environments.__vitest__.moduleGraph.idToModuleMap`: what `globalSetup` imported | no | yes | yes | with the next row also gone, a project with `globalSetup` is not cached: `main-module-list` |
| `runner.moduleCache` (vite-node): what `globalSetup` imported | yes | no | no | see above |
| `testModule.viteEnvironment.moduleGraph`: static imports of a file without V8 coverage | no | yes | yes | the next row is used; with both gone that file is not cached: `static-import-graph` |
| `project.vite.moduleGraph.getModuleById`: the same | yes | no | no | see above |
| `environment.plugins`, `pluginContainer.getSortedPlugins`, the names of Vite's transform plugins (projects given as paths) | yes | yes | yes | project not cached: `plugin-container` |
| `environment.moduleGraph.getModulesByFile`, `importedModules` | yes | yes | yes | only relative imports of runner and environment files are followed |
| `testModule.task.pool` / `task.meta.typecheck` | yes | yes | yes | a type test is treated as a run test and finds no worker record: not cached |
| `project.config.execArgv` | no | yes | yes | the preload is missing: parallel setup files and a custom environment, runner or snapshot environment are refused |
| `project.config.poolOptions.<pool>.execArgv` | yes | no | no | same |
| `config.fsModuleCache`, `experimental.fsModuleCache` | experimental | experimental | yes | switched off by the wrapper config and refused if still on |
| frames `loadEnv` called by `resolveConfig` under `node_modules/vite` | yes | yes | yes | every variable Vite copies becomes an input: fewer hits |
| `<vite>/dist/node/index.js` package layout | yes | yes | yes | `loadEnv` calls of Vite's own may be recorded: fewer hits |
| the shape of the module Vite makes from a JSON file (`trackJson`) | yes | yes | yes | the file is tracked whole; `track_json_skipped` in the run log |
| the `vite:import-glob` resolve option | yes | yes | yes | an aliased glob pattern may not resolve and would go untracked: not detected |
| where Vitest looks for a `__mocks__` file (mirrored, not called) | yes | yes | yes | not detected: the differential tests cover it |

### Workers and main-process hooks (`vitest-worker.cjs`)

| tc relies on | 3 | 4 | 5 | When it is gone |
| --- | --- | --- | --- | --- |
| `globalThis.__vitest_worker__` (`ctx.projectName`, `config`, `filepath`) | yes | yes | yes | file not cached: `worker-state` |
| `snapshotEnvironment.readSnapshotFile` and `.resolveRawPath` | yes | yes | yes | file not cached: `snapshot-environment` |
| `VitestTestRunner.prototype.onAfterRunSuite` in `runners.js` (only without `aroundAll` and ordered cleanups) | yes | no | no | every loaded module counts as executed; `runner-file-end` in the run log |
| vite-node frames loading modules | yes | no | no | every import counts as read: fewer hits |
| `runInlinedModule` / vite-node frames without a file name | yes | yes | yes | reads by config code may be taken for a tool's own |
| config bundles under `.vite-temp` or named `.timestamp-` | yes | yes | yes | same |
| Vite plugin names (`vite:`, `builtin:`, `alias`) | yes | yes | yes | listings by Vite's plugins count as inputs: fewer hits |

The public API tc also uses (`configureVitest` from Vitest 3.1, `createVitest`, the reporter hooks, `aroundAll` where it exists) is not listed.

## CI

`.github/workflows/ci.yml` runs on pull requests and pushes to `main`:

- `gofmt`, `go vet`, `golangci-lint`, `govulncheck`, `shellcheck` on `scripts/`, the JavaScript unit tests (run by the `tc` of that commit with the cache of earlier runs, then by `tc verify`), and the race detector on the packages that do not start Vitest;
- the Go tests against each fixture on Linux: all three with Node 24, plus Node 22 with Vitest 4;
- a short macOS job: the fast packages, `cmd/tc`, and the tests of files, links, locks, signals and disks (`PLATFORM_TESTS` in the workflow). Add a test there when it covers something macOS does differently. Run the whole suite on a Mac before a release.

## Release

Push a tag such as `v1.2.3`. `.github/workflows/release.yml` runs the whole CI, runs `scripts/release.sh` (archives for darwin and linux, arm64 and amd64, plus `checksums.txt`), attests build provenance and creates the GitHub release. `./scripts/release.sh v1.2.3` builds the same artifacts locally into `dist/`.

## Benchmark

`scripts/bench.sh <project-dir> <vitest target>` times plain Vitest, a cold `tc` run and a cached one. It runs `tc clean` in that project first.
