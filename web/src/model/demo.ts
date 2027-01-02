/**
 * Whether a demo served this page, which it then filled in. The page is built
 * without saying so.
 */
export function pageIsDemo(): boolean {
  return document.querySelector('meta[name="loadline-demo"][content="true"]') !== null;
}
