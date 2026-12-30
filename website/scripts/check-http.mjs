// Run against the site origin (production for RED, a CI preview for GREEN).
import assert from 'node:assert/strict';

const origin = new URL(process.argv[2]);
const canonical = new URL('https://became.bezrabotnyi.com');
const pages = ['', '/start', '/chatgpt', '/mcp-server', '/mcp-extension', '/docs'];
const cyrillic = /\p{Script=Cyrillic}/u;

for (const page of pages) {
  const path = `/en${page}`;
  const response = await fetch(new URL(path, origin), { redirect: 'manual' });
  assert.equal(response.status, 200, `GET ${path} must serve the English page directly`);
  const html = await response.text();
  assert.match(html, /<html\b[^>]*\blang=["']en["']/iu, `${path}: server-rendered html lang`);
  for (const value of [html.match(/<title>([^<]+)<\/title>/iu)?.[1],
    html.match(/<meta\b(?=[^>]*\bname=["']description["'])[^>]*\bcontent=["']([^"']+)["']/iu)?.[1]]) {
    assert.ok(value, `${path}: missing title or description`);
    assert.doesNotMatch(value, cyrillic, `${path}: mixed-language metadata`);
  }
  for (const [rel, href, language] of [
    ['canonical', `/en${page}`], ['alternate', `/en${page}`, 'en'],
    ['alternate', `/ru${page}`, 'ru'],
  ]) {
    const expected = new URL(href, canonical).href;
    assert.ok((html.match(/<link\b[^>]*>/giu) ?? []).some(link =>
      link.includes(`rel="${rel}"`) && link.includes(`href="${expected}"`) &&
      (!language || link.includes(`hreflang="${language}"`))), `${path}: missing ${rel} ${expected}`);
  }
}
console.log(`HTTP contract: ${pages.length} English pages serve localized metadata directly`);
