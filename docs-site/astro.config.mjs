import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

// The pages are the markdown files in ../docs. scripts/sync.mjs copies them
// into src/content/docs before every build; edit them in ../docs.
//
// The build goes to ../dist/site/docs, and scripts/website.mjs puts the
// website from ../marketing at ../dist/site, so that directory is the whole
// site as it is served.
export default defineConfig({
  site: 'https://forest.alphabeti.se',
  base: '/docs',
  trailingSlash: 'always',
  outDir: '../dist/site/docs',
  integrations: [
    starlight({
      title: 'Forest docs',
      description: 'Install Forest, enroll devices and manage them: guides, reference and help articles.',
      logo: { src: './src/assets/pine.svg', alt: '' },
      favicon: '/favicon.svg',
      customCss: ['./src/styles/forest.css'],
      social: [
        { icon: 'github', label: 'Forest on GitHub', href: 'https://github.com/leowilkin/forest-mdm' },
      ],
      lastUpdated: false,
      pagination: true,
      sidebar: [
        { label: 'Get started', items: [{ autogenerate: { directory: 'start' } }] },
        { label: 'Self-hosting', items: [{ autogenerate: { directory: 'self-hosting' } }] },
        { label: 'Platforms and enrollment', items: [{ autogenerate: { directory: 'platforms' } }] },
        { label: 'Managing devices', items: [{ autogenerate: { directory: 'manage' } }] },
        { label: 'API and MCP', collapsed: true, items: [{ autogenerate: { directory: 'api' } }] },
        { label: 'Help', items: [{ autogenerate: { directory: 'help' } }] },
        { label: 'Contributing', collapsed: true, items: [{ autogenerate: { directory: 'contributing' } }] },
      ],
    }),
  ],
});
