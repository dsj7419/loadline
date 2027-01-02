import { execFile, spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { promisify } from 'node:util';
import { expect, readToken } from './fixtures';

/** A computer with nothing on it but Loadline, which a test starts and stops. */
export type Computer = {
  /** Where the dashboard is, whichever server serves it. */
  readonly origin: string;
  readonly loadlineHome: string;
  /** Starts the server, or the demo in its place, and waits until it answers. */
  readonly start: (kind: 'server' | 'demo') => Promise<void>;
  /** Ends what runs, as `loadline stop` does. */
  readonly stop: () => Promise<void>;
  /**
   * Tells the server of an event of session, as the hook does. The page names
   * it by the first 8 characters of its ID.
   */
  readonly hook: (session: string, event: 'UserPromptSubmit' | 'SessionEnd') => Promise<void>;
  /** Ends what runs and removes every file. */
  readonly remove: () => Promise<void>;
};

/**
 * Makes such a computer in a temporary folder. The server and the demo use one
 * data directory and one port there, as they do on a user's. Neither finds a
 * claude to run, nor anything of the machine's own Claude Code or Loadline.
 *
 * On Windows the folder is below the user's local data: the temporary folder
 * can let other users in, and the server then refuses a data directory there.
 */
export async function makeComputer(): Promise<Computer> {
  const root = await mkdtemp(join(process.env['LOCALAPPDATA'] ?? tmpdir(), 'loadline-e2e-'));
  const loadlineHome = join(root, 'loadline');
  const configDir = join(root, '.claude');
  await mkdir(loadlineHome, { mode: 0o700 });
  await mkdir(configDir);
  const program = await loadlineProgram(root);
  const port = await freePort();
  const origin = `http://127.0.0.1:${port}`;
  await writeFile(
    join(loadlineHome, 'config.json'),
    JSON.stringify({ port, openOnStart: 'never', claudePath: join(root, 'no-claude') }),
    { mode: 0o600 },
  );
  const env = {
    HOME: root,
    USERPROFILE: root,
    APPDATA: root,
    LOCALAPPDATA: root,
    LOADLINE_HOME: loadlineHome,
    PATH: '',
  };
  let ended: Promise<unknown> | null = null;

  const post = async (path: string, body: string | null): Promise<void> => {
    const response = await fetch(`${origin}${path}`, {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-loadline-token': await readToken(loadlineHome) },
      body,
    });
    expect(response.ok, `POST ${path}: ${response.status} ${await response.text()}`).toBe(true);
  };

  const stop = async (): Promise<void> => {
    if (ended !== null) {
      await post('/api/stop', null);
      await ended;
      ended = null;
    }
  };

  return {
    origin,
    loadlineHome,
    start: async (kind) => {
      const args = ['serve', '--no-open', '--port', String(port), ...(kind === 'demo' ? ['--demo'] : [])];
      const server = spawn(program, args, { cwd: root, env, stdio: ['ignore', 'ignore', 'pipe'], windowsHide: true });
      const said: string[] = [];
      server.stderr.on('data', (chunk) => said.push(String(chunk)));
      const exit = once(server, 'exit');
      const answers = async (): Promise<boolean> => {
        if (server.exitCode !== null) {
          throw new Error(`loadline ${args.join(' ')} exited with ${server.exitCode}: ${said.join('')}`);
        }
        return fetch(`${origin}/healthz`).then(
          ({ ok }) => ok,
          () => false,
        );
      };
      try {
        await expect.poll(answers, { timeout: 15_000 }).toBe(true);
      } catch (error) {
        server.kill();
        await exit;
        throw error;
      }
      ended = exit;
    },
    stop,
    hook: async (session, event) => {
      const payload = { session_id: session, hook_event_name: event, cwd: join(root, 'harbor-api') };
      const id = randomBytes(8).toString('hex');
      await post('/ingest/hook', JSON.stringify({ v: 1, id, kind: 'hook', at: new Date().toISOString(), configDir, payload }));
    },
    remove: async () => {
      await stop();
      await rm(root, { recursive: true, force: true, maxRetries: 5 });
    },
  };
}

// The program CI built, or one compiled from source into folder.
async function loadlineProgram(folder: string): Promise<string> {
  const given = process.env['LOADLINE_BIN'];
  if (given !== undefined && given !== '') {
    return resolve(given);
  }
  const program = join(folder, process.platform === 'win32' ? 'loadline.exe' : 'loadline');
  await promisify(execFile)('go', ['build', '-o', program, '../cmd/loadline']);
  return program;
}

async function freePort(): Promise<number> {
  const server = createServer().listen(0, '127.0.0.1');
  await once(server, 'listening');
  const address = server.address();
  server.close();
  await once(server, 'close');
  if (address === null || typeof address === 'string') {
    throw new Error('the system assigned no port');
  }
  return address.port;
}
