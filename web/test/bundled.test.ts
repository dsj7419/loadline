import { describe, expect, it } from 'vitest';
import { bundleProblems, packagesOf } from '../bundled.mjs';

describe('packagesOf', () => {
  it('names each package once, by its key in the lock file', () => {
    expect(
      packagesOf([
        'src/main.tsx',
        'node_modules/preact/dist/preact.module.js',
        'node_modules/preact/hooks/dist/hooks.module.js',
        'node_modules/@preact/signals/dist/signals.module.js',
      ]),
    ).toEqual(['node_modules/preact', 'node_modules/@preact/signals']);
  });

  it('tells a package nested in another from the one at the top', () => {
    expect(
      packagesOf([
        'node_modules/aria-query/lib/index.js',
        'node_modules/@testing-library/dom/node_modules/aria-query/lib/index.js',
        'node_modules/pretty-format/node_modules/@jest/types/index.js',
      ]),
    ).toEqual([
      'node_modules/aria-query',
      'node_modules/@testing-library/dom/node_modules/aria-query',
      'node_modules/pretty-format/node_modules/@jest/types',
    ]);
  });

  it('takes a copy that a package ships inside itself for part of that package', () => {
    expect(packagesOf(['node_modules/a/dist/node_modules/b/index.js'])).toEqual(['node_modules/a']);
  });

  it('reads an input that esbuild gives a namespace', () => {
    expect(packagesOf(['(disabled):node_modules/a/node.js'])).toEqual(['node_modules/a']);
  });
});

describe('bundleProblems', () => {
  const locked = {
    '': { version: '0.0.0' },
    'node_modules/preact': { version: '11.0.0' },
    'node_modules/@fontsource/inter': { version: '5.0.0' },
    'node_modules/@testing-library/dom': { version: '10.0.0', dev: true },
  };

  it('finds nothing wrong with noticed packages under dependencies', () => {
    expect(
      bundleProblems({
        bundled: ['node_modules/preact'],
        copied: ['node_modules/@fontsource/inter'],
        noticed: ['preact'],
        locked,
      }),
    ).toEqual([]);
  });

  it('names a bundled and a copied package that the lock file marks as development only', () => {
    expect(
      bundleProblems({
        bundled: ['node_modules/preact', 'node_modules/@testing-library/dom'],
        copied: ['node_modules/@testing-library/dom'],
        noticed: ['preact', '@testing-library/dom'],
        locked,
      }),
    ).toEqual([expect.stringContaining('node_modules/@testing-library/dom is only a development dependency')]);
  });

  it('names a package that the lock file does not have', () => {
    expect(
      bundleProblems({ bundled: ['node_modules/stray'], copied: [], noticed: ['stray'], locked }),
    ).toEqual([expect.stringContaining('node_modules/stray is not in package-lock.json')]);
  });

  it('names a bundled package whose license is not copied', () => {
    expect(bundleProblems({ bundled: ['node_modules/preact'], copied: [], noticed: [], locked })).toEqual([
      expect.stringContaining('preact has no entry in bundleLicenses'),
    ]);
  });
});
