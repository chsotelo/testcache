// Passed to every test worker with --require, so that tc's hooks exist before a custom
// environment or a setup file runs. It must never fail the worker: without it the setup file
// installs the hooks and refuses to cache what it could not observe.
try {
  require('./worker-bundle.cjs').preload();
} catch {
  // Reported by the setup file, which loads the same module.
}
