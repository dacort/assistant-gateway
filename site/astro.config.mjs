import { defineConfig } from 'astro/config';

export default defineConfig({
  site: 'https://assistant-gateway.1dot21.com',
  trailingSlash: 'ignore',
  markdown: { shikiConfig: { themes: { light: 'github-light', dark: 'github-dark' } } },
});
