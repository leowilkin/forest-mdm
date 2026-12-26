// Puts the Forest website (../marketing) next to the built docs, so that
// ../dist/site is the whole site: the website at / and the docs at /docs.
import { cpSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
cpSync(resolve(here, '../../marketing'), resolve(here, '../../dist/site'), { recursive: true });
console.log('website: copied marketing/ into dist/site');
