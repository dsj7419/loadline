import type { ComponentChildren } from 'preact';
import type { LinkStatus } from './Header';

type NoticeProps = {
  readonly status: LinkStatus;
  /** Loads the page afresh from the server. */
  readonly onReload: () => void;
};

/** Why the page no longer follows the server, and what to do about it. */
export function Notice({ status, onReload, hasView }: NoticeProps & { readonly hasView: boolean }) {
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
    // Reconnecting on its own needs no notice, but once there is a view to show,
    // say it is the last one — most of all after an idle server has ended.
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
export function UpdateNotice({ status, onReload }: NoticeProps) {
  const updated = status === 'updated';
  return (
    <div class={updated ? 'notice notice-quiet' : 'notice-idle'}>
      <p role="status">{updated && 'Loadline was updated. Reload to use the new page.'}</p>
      {updated && <ReloadButton onReload={onReload} />}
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
