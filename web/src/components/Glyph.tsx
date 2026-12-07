import type { Issue, WorkflowState } from '../api';

// The state vocabulary: a 12px line glyph in currentColor, always shown next
// to a text label (the glyph is aria-hidden). Meaning never rides on color.
export type GlyphKind =
  | 'waiting' // filled dot: waiting on you
  | 'stopped' // filled square
  | 'running' // spinning arc
  | 'progress' // half-filled circle
  | 'review' // ring with dot
  | 'ready' // empty circle
  | 'blocked' // dashed circle
  | 'done' // check
  | 'not-started'; // dotted circle

export function Glyph({ kind, className = '' }: { kind: GlyphKind; className?: string }) {
  const common = {
    width: 12,
    height: 12,
    viewBox: '0 0 12 12',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.25,
    'aria-hidden': true,
    'data-glyph': kind,
    className: `shrink-0 ${kind === 'running' ? 'spin' : ''} ${className}`,
  } as const;
  switch (kind) {
    case 'waiting':
      return (
        <svg {...common}>
          <circle cx="6" cy="6" r="3.5" fill="currentColor" stroke="none" />
        </svg>
      );
    case 'stopped':
      return (
        <svg {...common}>
          <rect x="2.5" y="2.5" width="7" height="7" rx="1" fill="currentColor" stroke="none" />
        </svg>
      );
    case 'running':
      return (
        <svg {...common}>
          <path d="M6 1.5a4.5 4.5 0 1 1-4.5 4.5" strokeLinecap="round" />
        </svg>
      );
    case 'progress':
      return (
        <svg {...common}>
          <circle cx="6" cy="6" r="4.5" />
          <path d="M6 1.5a4.5 4.5 0 0 1 0 9z" fill="currentColor" stroke="none" />
        </svg>
      );
    case 'review':
      return (
        <svg {...common}>
          <circle cx="6" cy="6" r="4.5" />
          <circle cx="6" cy="6" r="1.75" fill="currentColor" stroke="none" />
        </svg>
      );
    case 'ready':
      return (
        <svg {...common}>
          <circle cx="6" cy="6" r="4.5" />
        </svg>
      );
    case 'blocked':
      return (
        <svg {...common}>
          <circle cx="6" cy="6" r="4.5" strokeDasharray="2.4 1.6" />
        </svg>
      );
    case 'done':
      return (
        <svg {...common}>
          <path d="M2.5 6.25 5 8.75l4.5-5.5" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case 'not-started':
      return (
        <svg {...common}>
          <circle cx="6" cy="6" r="4.5" strokeDasharray="0.6 1.9" strokeLinecap="round" />
        </svg>
      );
  }
}

// stateGlyph picks the glyph for a workflow state from its category (and its
// name, for a review state, which is a "started" state named like "In Review").
export function stateGlyph(category: WorkflowState['category'] | string, name = ''): GlyphKind {
  switch (category) {
    case 'backlog':
      return 'not-started';
    case 'unstarted':
      return 'ready';
    case 'started':
      return /review/i.test(name) ? 'review' : 'progress';
    case 'completed':
      return 'done';
    case 'canceled':
      return 'stopped';
  }
  return 'ready';
}

// issueGlyph is stateGlyph, except that a blocked issue that is not finished
// shows as blocked.
export function issueGlyph(iss: Pick<Issue, 'state_category' | 'state_name' | 'blocked_by_count'>): GlyphKind {
  const done = iss.state_category === 'completed' || iss.state_category === 'canceled';
  if (!done && iss.blocked_by_count > 0) return 'blocked';
  return stateGlyph(iss.state_category, iss.state_name);
}

// isFaded: done, canceled and blocked issues fade to dim text.
export function isFaded(iss: Pick<Issue, 'state_category' | 'blocked_by_count'>): boolean {
  return iss.state_category === 'completed' || iss.state_category === 'canceled' || iss.blocked_by_count > 0;
}
