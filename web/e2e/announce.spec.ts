import { expect, test, type Page } from '@playwright/test';
import type { View } from '../src/api/types';
import { alertOf, sessionOf, viewOf } from '../test/fixtures';
import { startScriptedServer, type ScriptedServer } from './scripted';

// A view in which the named sessions wait for the user, and one works.
function asking(...names: readonly string[]): View {
  return viewOf({
    alerts: names.map((name) => alertOf({ session: name, message: `${name} needs you: permission prompt` })),
    sessions: [
      sessionOf({ id: 'harbor-api', name: 'harbor-api', state: 'working' }),
      ...names.map((name) =>
        sessionOf({ id: name, name, state: 'needs_you', waitReason: 'permission prompt', waitTool: 'Edit', waitTarget: '…/tracker/view.go' }),
      ),
    ],
  });
}

let server: ScriptedServer;

test.beforeEach(async () => {
  server = await startScriptedServer(asking('copper-lantern'));
});

test.afterEach(async () => {
  await server.close();
});

type Node = {
  readonly nodeId: string;
  readonly parentId?: string;
  readonly ignored: boolean;
  readonly role?: { readonly value?: unknown };
  readonly name?: { readonly value?: unknown };
};

// The words of every status region in the browser's accessibility tree, which is
// what a screen reader goes by.
async function statusRegions(page: Page): Promise<readonly string[]> {
  const cdp = await page.context().newCDPSession(page);
  const { nodes }: { readonly nodes: readonly Node[] } = await cdp.send('Accessibility.getFullAXTree');
  await cdp.detach();
  const byId = new Map(nodes.map((node) => [node.nodeId, node]));
  const regionOf = (node: Node | undefined): Node | undefined =>
    node === undefined || node.role?.value === 'status' ? node : regionOf(byId.get(node.parentId ?? ''));
  return nodes
    .filter((node) => !node.ignored && node.role?.value === 'StaticText' && regionOf(node) !== undefined)
    .map((node) => String(node.name?.value));
}

test('a screen reader finds a new request in a live region, beside the page and its open details', async ({ page }) => {
  await page.goto(server.url);
  await expect(page.getByRole('button', { name: /copper-lantern/ })).toBeVisible();
  expect(await statusRegions(page)).toEqual(['Live']);

  // One is answered as another begins to wait, so there is one alert as before.
  server.send(asking('tidewater'));
  await expect.poll(async () => statusRegions(page)).toEqual(['Live', 'tidewater needs you: Edit …/tracker/view.go']);

  await page.getByRole('button', { name: /harbor-api/ }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  server.send(asking('tidewater', 'quill'));
  await expect.poll(async () => statusRegions(page)).toEqual(['quill needs you: Edit …/tracker/view.go']);
});
