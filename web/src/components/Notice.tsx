import type { ComponentChildren } from 'preact';
import type { LinkStatus } from './Header';

type UpdateNoticeProps = {
  readonly status: LinkStatus;
  /** Loads the page afresh from the server. */
  readonly onReload: () => void;
};

type NoticeProps = UpdateNoticeProps & {
  /** Whether the page is from a demo. */
  readonly demo: boolean;
  /** Whether there is a last update to show. */
  readonly hasView: boolean;
};

/** Why the page no longer follows the server, and what to do about it. */
export function Notice({ status, demo, onReload, hasView }: NoticeProps) {
  switch (status) {
    case 'signed_out':
      return (
        <div class="notice">
          <p role="alert">
            Signed out — run <code>loadline open</code> to sign in again.
          </p>
        </div>
      );
    // The versions are only known to differ, not which of them is the newer.
    case 'outdated':
      return (
        <ReloadNotice onReload={onReload}>
          This page is from another version than the Loadline server. Reload to see live data.
        </ReloadNotice>
      );
    case 'unreadable':
      return (
        <ReloadNotice onReload={onReload}>
          The Loadline server sent something this page cannot read.
        </ReloadNotice>
      );
    case 'replaced':
      return (
        <ReloadNotice onReload={onReload}>
          {demo
            ? 'The demo has ended, and your own Loadline server runs now. Reload to see your sessions.'
            : "A demo runs in the Loadline server's place. End it to get your sessions back, or reload to see it."}
        </ReloadNotice>
      );
    case 'reconnecting':
      return hasView ? (
        <div class="notice">
          <p role="status">Reconnecting. Showing the last update.</p>
        </div>
      ) : null;
    case 'connecting':
    case 'live':
    case 'updated':
      return null;
  }
}

type ReloadNoticeProps = {
  readonly onReload: () => void;
  readonly children: ComponentChildren;
};

function ReloadNotice({ onReload, children }: ReloadNoticeProps) {
  return (
    <div class="notice">
      <p role="alert">{children}</p>
      <ReloadButton onReload={onReload} />
    </div>
  );
}

/**
 * The quiet line of a page that still follows the server, though the server
 * has another page by now. Its live region is there, empty, while there is
 * nothing to say: a screen reader may miss one that comes with its words.
 */
export function UpdateNotice({ status, onReload }: UpdateNoticeProps) {
  const updated = status === 'updated';
  return (
    <div class={updated ? 'notice notice-quiet' : 'notice-idle'}>
      <p role="status">{updated && 'Loadline was updated. Reload to use the new page.'}</p>
      {updated && <ReloadButton onReload={onReload} />}
    </div>
  );
}

/** The quiet line of a server without its history, in a live region of the same kind. */
export function HistoryNotice({ off }: { readonly off: boolean }) {
  return (
    <div class={off ? 'notice notice-quiet' : 'notice-idle'}>
      <p role="status">
        {off && (
          <>
            The history is off. Totals count only since the server started, and are lost when it stops.{' '}
            <code>loadline.log</code> in the data directory says why.
          </>
        )}
      </p>
    </div>
  );
}

function ReloadButton({ onReload }: { readonly onReload: () => void }) {
  return (
    <button type="button" class="notice-action" onClick={onReload}>
      Reload
    </button>
  );
}
