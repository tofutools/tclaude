// With NODE_COMPILE_CACHE set, Node keeps the compiled code of every module, by its path, when the
// process ends. The harness gives each test its own copy of the dashboard's modules at a new path
// (preact-harness.mjs), so nothing kept is ever used again: a run leaves thousands of files. Only
// the environment that Node starts with can turn that off, so start this test file's process anew
// without it. That is the same process (execve) for whoever started it, and it comes before the
// first test, as imports do. Nothing to do where the cache is off, as in the Go wrapper.
// Not by name: on a Node without it, such an import would fail.
import nodeModule from 'node:module';

if (process.argv[1]?.endsWith('.test.mjs') && nodeModule.getCompileCacheDir?.() && process.execve) {
  process.execve(
    process.execPath,
    [process.argv0, ...process.execArgv, ...process.argv.slice(1)],
    { ...process.env, NODE_DISABLE_COMPILE_CACHE: '1' },
  );
}
