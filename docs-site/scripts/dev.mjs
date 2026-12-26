// Runs the docs site locally: keeps src/content/docs in step with ../docs and
// starts the Astro development server.
import { spawn } from 'node:child_process';

const options = { stdio: 'inherit', shell: process.platform === 'win32' };
const sync = spawn(process.execPath, ['scripts/sync.mjs', '--watch'], options);
const astro = spawn('astro', ['dev', ...process.argv.slice(2)], options);

astro.on('exit', (code) => {
  sync.kill();
  process.exit(code ?? 0);
});
for (const signal of ['SIGINT', 'SIGTERM']) {
  process.on(signal, () => astro.kill(signal));
}
