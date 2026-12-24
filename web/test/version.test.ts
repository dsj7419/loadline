// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { knownVersion, pageVersion } from '../src/model/version';

describe('knownVersion', () => {
  it.each(['0.2.0', '0.2.0-rc.1+build.7', 'v0.2.0-3-gabc1234-dirty', 'dev', '0'.repeat(64)])('knows %s', (version) => {
    expect(knownVersion(version)).toBe(version);
  });

  it.each(['', ' ', '0.2.0\n', '0.2 0', '<b>', '"', '0.2.0~deb1', '٠.٢', '0'.repeat(65)])('does not know %j', (text) => {
    expect(knownVersion(text)).toBeNull();
  });
});

describe('pageVersion', () => {
  afterEach(() => {
    document.head.innerHTML = '';
  });

  it('reads the version the server filled in', () => {
    document.head.innerHTML = '<meta name="loadline-version" content="0.2.0">';
    expect(pageVersion()).toBe('0.2.0');
  });

  it('is unknown in a page without the element', () => {
    expect(pageVersion()).toBeNull();
  });

  it('is unknown in the page as it is built', () => {
    const page = readFileSync(join(import.meta.dirname, '..', 'index.html'), 'utf8');
    document.head.innerHTML = page.slice(page.indexOf('<head>') + '<head>'.length, page.indexOf('</head>'));
    expect(document.querySelectorAll('meta[name="loadline-version"]')).toHaveLength(1);
    expect(pageVersion()).toBeNull();
  });
});
