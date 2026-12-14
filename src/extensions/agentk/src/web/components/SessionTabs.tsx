import { useEffect, useRef } from 'react';
import type { Session } from '../../shared/types';
import { cx, dotState, joinedPartSelected, reviewBadge, sessionTabTitle, sidewaysWheel } from '../util';
import { HarnessLogo, ReviewSegment, StageChip, StatusDot } from './common';

/** The house drawn on the project home's tab. */
export function HomeIcon({ size = 16 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M3 11l9-8 9 8" />
      <path d="M5 10v10h5v-6h4v6h5V10" />
    </svg>
  );
}

/**
 * A project's session tabs: above the terminal on a desktop, in the app bar on a phone, and on a
 * desktop also above the project home. A task with a code review is one joined tab: the task's part,
 * then the review's (the magnifier), inside one border. The strip scrolls sideways with no
 * scrollbar (an overlay one covers the names), a vertical wheel scrolls it too, and the selected tab
 * is scrolled into view. With `home` (the desktop), the project home's tab sits at the right end of
 * the line, outside the part that scrolls, so it stays in view however many sessions there are.
 */
export function SessionTabs({
  sessions,
  selectedId,
  findingsOpen,
  mobile,
  harnessLogos,
  home,
  onSelect,
  onOpenReview,
  onRename,
  onNewSession,
}: {
  sessions: Session[];
  /** The session on screen; null on the project home. */
  selectedId: string | null;
  /** The selected task's code-review findings are open beside it (its review's part is selected). */
  findingsOpen: boolean;
  mobile: boolean;
  /** Show each session's harness logo: open sessions run on more than one harness and the setting is on. */
  harnessLogos: boolean;
  /** The project home's tab: whether the home is on screen, and what opens it. */
  home?: { selected: boolean; onOpen: () => void };
  /** A task's part was clicked. */
  onSelect: (s: Session) => void;
  /** A task's review part (the magnifier) was clicked. */
  onOpenReview: (s: Session) => void;
  onRename: (sessionId: string) => void;
  onNewSession: () => void;
}) {
  const ref = useRef<HTMLDivElement>(null);
  // Also as the tabs mount (the rail stops listing the sessions or is hidden, or the home opens).
  useEffect(() => {
    ref.current?.querySelector('.tab.sel, .review-seg.sel')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }, [selectedId]);

  const tabs = (
    <div
      className="tabs"
      role="tablist"
      ref={ref}
      onWheel={(e) => {
        e.currentTarget.scrollLeft += sidewaysWheel(e, e.currentTarget.clientWidth);
      }}
    >
      {sessions.map((s) => {
        const part = joinedPartSelected(s, selectedId, findingsOpen);
        const tab = (
          <button
            key={s.id}
            role="tab"
            aria-selected={part === 'task'}
            className={cx('tab', part === 'task' && 'sel')}
            onClick={() => onSelect(s)}
            onDoubleClick={mobile ? undefined : () => onRename(s.id)}
            title={sessionTabTitle(s) + (mobile ? '' : '\nDouble-click to rename')}
          >
            <StatusDot status={dotState(s)} phase={s.id} />
            {harnessLogos && <HarnessLogo harness={s.harness} />}
            <span className="tab-name">{s.name}</span>
            <StageChip session={s} />
          </button>
        );
        // A settled review (done, LGTM) leaves the tab; its findings open from the ⋯ menu.
        const review = reviewBadge(s);
        if (!review) return tab;
        return (
          <span key={s.id} className={cx('tab-joined', part && 'has-sel')}>
            {tab}
            <ReviewSegment review={review} selected={part === 'review'} className="tab-review" tab onOpen={() => onOpenReview(s)} />
          </span>
        );
      })}
      <button className="tab new" onClick={onNewSession} title="New session" aria-label="New session">
        +
      </button>
    </div>
  );
  if (!home) return tabs;
  return (
    <div className="tabs-line">
      {tabs}
      <button
        className={cx('tab home', home.selected && 'sel')}
        onClick={home.onOpen}
        aria-current={home.selected ? 'page' : undefined}
        title="Project home"
        aria-label="Project home"
      >
        <HomeIcon />
      </button>
    </div>
  );
}
