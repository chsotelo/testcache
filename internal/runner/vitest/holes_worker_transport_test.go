package vitest

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ownNodeModules replaces the fixture copy's node_modules symlink with a real directory that
// links every installed package, so a test can add packages without touching the shared fixture.
func ownNodeModules(t *testing.T, projDir string) string {
	t.Helper()
	dir := filepath.Join(projDir, string(dirNodeModules))
	shared, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(shared)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.Symlink(filepath.Join(shared, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// writePackages writes files of test-only packages into a node_modules made by
// ownNodeModules. Each top-level entry there is a link to the shared fixture's package: the
// link is removed first, so a package the fixture really installs (debug, for one) is
// replaced in this copy and never written through.
func writePackages(t *testing.T, modules string, files map[string]string) {
	t.Helper()
	for rel := range files {
		top := filepath.Join(modules, strings.SplitN(rel, "/", 2)[0])
		if info, err := os.Lstat(top); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(top); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeTree(t, modules, files)
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// setupTransportFixture installs stand-ins for thread-stream, a pino-like loader and a
// transport, shaped like the real packages: the worker imports workerData.filename and hands it
// workerData.workerData, and the loader requires every target.
func setupTransportFixture(t *testing.T) string {
	t.Helper()
	projDir := setupFullFixtureCopy(t)
	modules := ownNodeModules(t, projDir)
	writePackages(t, modules, map[string]string{
		"thread-stream/lib/worker.js": `const { workerData } = require('node:worker_threads');
const { pathToFileURL } = require('node:url');
(async () => {
  const mod = await import(pathToFileURL(workerData.filename).href);
  await (mod.default || mod)(workerData.workerData);
  process.exit(0);
})().catch(() => process.exit(3));
`,
		"fake-pino/lib/worker.js": `module.exports = async (options) => {
  const list = options.targets || (options.target ? [options] : []);
  for (const item of list) {
    try { require(item.target); } catch {}
  }
};
`,
		"fake-transport/index.js": "module.exports = {};\n",
		"other-worker/worker.js":  "process.exit(0);\n",
	})
	writeTree(t, projDir, map[string]string{
		"tests/own-transport.cjs":   "module.exports = {};\n",
		"tests/own-loader.cjs":      "module.exports = async () => {};\n",
		"linked-transport/index.js": "module.exports = {};\n",
	})
	// A workspace package: linked into node_modules, but its code lives in the project.
	if err := os.Symlink(filepath.Join(projDir, "linked-transport"), filepath.Join(modules, "linked-transport")); err != nil {
		t.Fatal(err)
	}
	return projDir
}

// transportTest is a test file that starts one worker thread the way pino starts a transport.
// entry, filename and target are JavaScript expressions.
func transportTest(entry, filename, target string) string {
	return `import { createRequire } from 'node:module';
import { pathToFileURL } from 'node:url';
import { Worker } from 'node:worker_threads';
import { expect, it } from 'vitest';
const req = createRequire(import.meta.url);
it('logs through a transport thread', async () => {
  const code = await new Promise((resolve, reject) => {
    const w = new Worker(` + entry + `, {
      workerData: { filename: ` + filename + `, workerData: { targets: [{ target: ` + target + `, options: { colorize: true } }] } },
    });
    w.on('exit', resolve);
    w.on('error', reject);
  });
  expect(code).toBe(0);
});
`
}

const (
	threadStreamEntry = `req.resolve('thread-stream/lib/worker.js')`
	pinoLoader        = `req.resolve('fake-pino/lib/worker.js')`
)

// A logger transport thread that loads only installed packages does not stop a test file from
// being cached: every module it runs is pinned by the lockfile and the install marker.
func TestVitestInstalledLoggerTransportIsCached(t *testing.T) {
	projDir := setupTransportFixture(t)
	target := "tests/transport.test.ts"
	for name, expr := range map[string]string{
		"bare specifier": `'fake-transport'`,
		"absolute path":  `req.resolve('fake-transport')`,
		"file url":       `pathToFileURL(req.resolve('fake-transport')).href`,
	} {
		t.Run(name, func(t *testing.T) {
			source := transportTest(threadStreamEntry, pinoLoader, expr)
			writeFixtureFile(t, filepath.Join(projDir, filepath.FromSlash(target)), source)
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: "tc: 1 file, 1 cached, 0 run"})
		})
	}
}

// Anything else a worker thread could load is invisible to tc, so the file is run every time
// and explain says why.
func TestVitestOtherWorkerThreadsAreNeverCached(t *testing.T) {
	projDir := setupTransportFixture(t)
	abs := func(rel string) string {
		return strconv.Quote(filepath.Join(projDir, filepath.FromSlash(rel)))
	}
	cases := map[string]string{
		"transport written in the project": transportTest(threadStreamEntry, pinoLoader, abs("tests/own-transport.cjs")),
		"relative transport target":        transportTest(threadStreamEntry, pinoLoader, `'./own-transport.cjs'`),
		"target that does not resolve":     transportTest(threadStreamEntry, pinoLoader, `'no-such-transport'`),
		"workspace package as transport":   transportTest(threadStreamEntry, pinoLoader, `'linked-transport'`),
		"loader written in the project":    transportTest(threadStreamEntry, abs("tests/own-loader.cjs"), `'fake-transport'`),
		"another installed worker script":  transportTest(`req.resolve('other-worker/worker.js')`, pinoLoader, `'fake-transport'`),
		"target that is not a string":      transportTest(threadStreamEntry, pinoLoader, `{ nested: 'fake-transport' }`),
	}
	i := 0
	for name, source := range cases {
		i++
		target := "tests/worker-case-" + strconv.Itoa(i) + ".test.ts"
		t.Run(name, func(t *testing.T) {
			writeFixtureFile(t, filepath.Join(projDir, filepath.FromSlash(target)), source)
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
			assertRunOutcome(t, projDir, target, runExpectation{summarySubstr: summaryOneRun})
			assertExplainContains(t, projDir, target, "spawned a process:")
		})
	}
}
