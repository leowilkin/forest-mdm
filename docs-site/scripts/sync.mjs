// Copies ../docs into src/content/docs, where Starlight reads it.
//
// The markdown in docs/ is the source: it links between pages with relative
// links to .md files, so it also reads correctly on GitHub. This script turns
// those links into site URLs and stops the build when a link points at a page
// or heading that does not exist.
//
//   node scripts/sync.mjs           copy once
//   node scripts/sync.mjs --watch   copy, then again whenever docs/ changes
import { cpSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync, watch, writeFileSync } from 'node:fs';
import { dirname, extname, join, posix, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const source = resolve(here, '../../docs');
const target = resolve(here, '../src/content/docs');
const base = '/docs';

// Pages that keep their place in the repository but sit elsewhere on the site.
const moved = { 'ARCHITECTURE.md': 'contributing/architecture.md' };

function walk(dir) {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    return statSync(path).isDirectory() ? walk(path) : [path];
  });
}

const toPosix = (path) => path.split(sep).join('/');
const sitePath = (file) => moved[file] ?? file;

// The URL of a page, from its path relative to docs/.
function route(file) {
  const slug = sitePath(file).replace(/\.md$/, '').replace(/(^|\/)index$/, '');
  return `${base}/${slug}${slug ? '/' : ''}`;
}

// The id Starlight gives a heading: the same rules as github-slugger.
function slugger() {
  const seen = new Map();
  return (text) => {
    const slug = text
      .toLowerCase()
      .replace(/[^\p{L}\p{M}\p{N}\p{Pc}\- ]/gu, '')
      .replace(/ /g, '-');
    const count = seen.get(slug) ?? 0;
    seen.set(slug, count + 1);
    return count ? `${slug}-${count}` : slug;
  };
}

// Calls fn for every line outside fenced code blocks; fn returns the new line.
function mapProse(text, fn) {
  let fence = null;
  return text
    .split('\n')
    .map((line) => {
      const mark = line.match(/^\s*(```+|~~~+)/);
      if (mark) {
        if (!fence) fence = mark[1];
        else if (mark[1].startsWith(fence)) fence = null;
        return line;
      }
      return fence ? line : fn(line);
    })
    .join('\n');
}

function headings(text) {
  const slug = slugger();
  const ids = new Set();
  mapProse(text, (line) => {
    const heading = line.match(/^#{1,6}\s+(.*?)\s*#*\s*$/);
    if (heading) {
      const plain = heading[1]
        .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
        .replace(/[`*_]/g, '');
      ids.add(slug(plain));
    }
    return line;
  });
  return ids;
}

// Pages written without front matter (the ones that predate the site) get
// their title from the first heading.
function withFrontMatter(text, file) {
  if (text.startsWith('---\n')) return text;
  const heading = text.match(/^#\s+(.+)\n/m);
  if (!heading) throw new Error(`${file}: add front matter with a title, or start with a "# Heading"`);
  const body = text.replace(heading[0], '');
  return `---\ntitle: ${JSON.stringify(heading[1].trim())}\n---\n${body}`;
}

function sync() {
  const files = walk(source).map((path) => toPosix(relative(source, path)));
  const pages = files.filter((file) => extname(file) === '.md');
  const texts = new Map(pages.map((file) => [file, readFileSync(join(source, file), 'utf8')]));
  const anchors = new Map(pages.map((file) => [file, headings(texts.get(file))]));
  const problems = [];

  rmSync(target, { recursive: true, force: true });
  for (const file of files) {
    const out = join(target, sitePath(file));
    mkdirSync(dirname(out), { recursive: true });
    if (!texts.has(file)) {
      cpSync(join(source, file), out);
      continue;
    }
    const text = mapProse(withFrontMatter(texts.get(file), file), (line) =>
      line.replace(/(\]\()([^)\s]+)(\))/g, (whole, open, href, close) => {
        if (/^([a-z][a-z0-9+.-]*:|\/|#)/i.test(href)) {
          if (href.startsWith('#') && !anchors.get(file).has(href.slice(1))) {
            problems.push(`${file}: no heading "${href}" on this page`);
          }
          return whole;
        }
        const [path, anchor] = href.split('#');
        if (extname(path) !== '.md') return whole;
        const linked = posix.normalize(posix.join(posix.dirname(file), path));
        if (!texts.has(linked)) {
          problems.push(`${file}: link to "${href}", but docs/${linked} does not exist`);
          return whole;
        }
        if (anchor && !anchors.get(linked).has(anchor)) {
          problems.push(`${file}: link to "${href}", but docs/${linked} has no heading "#${anchor}"`);
        }
        return `${open}${route(linked)}${anchor ? `#${anchor}` : ''}${close}`;
      }),
    );
    writeFileSync(out, text);
  }
  if (problems.length) {
    throw new Error(`Fix these links in docs/:\n  ${problems.join('\n  ')}`);
  }
  console.log(`docs: copied ${pages.length} pages`);
}

function run() {
  try {
    sync();
    return true;
  } catch (error) {
    console.error(error.message);
    return false;
  }
}

if (process.argv.includes('--watch')) {
  run();
  let timer;
  watch(source, { recursive: true }, () => {
    clearTimeout(timer);
    timer = setTimeout(run, 100);
  });
} else if (!run()) {
  process.exit(1);
}
