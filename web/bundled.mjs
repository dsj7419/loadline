// Tells build.mjs which npm packages the dashboard contains, and what is wrong
// with them. A release's SBOM lists the packages that package-lock.json does
// not mark as needed for development only, so one that is marked, and is in the
// dashboard all the same, would be missing from it.

/** @typedef {{ version?: string, dev?: boolean }} LockedPackage */

/** The part of a path that leads to an installed package, below others or not. */
const installed = /(?:^|[/:])((?:node_modules\/(?:@[^/]+\/)?[^/]+\/)+)/;

/**
 * Returns the packages that hold the files, each once, by the key that
 * package-lock.json has them under.
 * @param {string[]} files paths from the folder of package-lock.json, with /
 * @returns {string[]}
 */
export function packagesOf(files) {
  const keys = files.flatMap((file) => installed.exec(file)?.[1]?.slice(0, -1) ?? []);
  return [...new Set(keys)];
}

/**
 * Returns a sentence for each thing wrong with what the dashboard contains.
 * @param {object} contents
 * @param {string[]} contents.bundled the packages in app.js and app.css
 * @param {string[]} contents.copied the packages that files are copied from
 * @param {string[]} contents.noticed the names of those whose license is copied for the bundle
 * @param {Record<string, LockedPackage>} contents.locked the packages in package-lock.json
 * @returns {string[]}
 */
export function bundleProblems({ bundled, copied, noticed, locked }) {
  const unlisted = [...new Set([...bundled, ...copied])].flatMap((key) => {
    const entry = locked[key];
    if (!entry) {
      return [`${key} is not in package-lock.json, so the release's SBOM would not list it.`];
    }
    return entry.dev
      ? [
          `${key} is only a development dependency, so the release's SBOM would not list it. ` +
            'Move it, or the package that needs it, to dependencies in package.json.',
        ]
      : [];
  });
  const names = new Set(bundled.map((key) => key.replace(/^.*node_modules\//, '')));
  const unnoticed = [...names]
    .filter((name) => !noticed.includes(name))
    .map((name) => `${name} has no entry in bundleLicenses, so its license would not accompany the bundle.`);
  return [...unlisted, ...unnoticed];
}
