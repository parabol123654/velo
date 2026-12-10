import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Plus,
  Search,
  LayoutGrid,
  List,
  Inbox,
  Timer,
  GanttChart,
  Settings,
  Sun,
  Moon,
  Monitor,
  LogOut,
  Trash2,
  Filter,
  Bookmark,
  Pencil,
  X,
  Bell,
} from 'lucide-react';
import {
  api,
  assignableUsers,
  Cycle,
  getPriorityMeta,
  Issue,
  Label,
  Notification,
  Project,
  queryFilterParams,
  SavedFilter,
  User,
  WorkflowState,
} from './api';
import { AuthScreen } from './components/AuthScreen';
import { CommandPalette } from './components/CommandPalette';
import { IssueDrawer } from './components/IssueDrawer';
import { CyclesView } from './components/CyclesView';
import { TimelineView } from './components/TimelineView';
import { InboxView } from './components/InboxView';
import { NewIssueModal } from './components/NewIssueModal';
import { NewProjectModal } from './components/NewProjectModal';
import { SettingsModal } from './components/SettingsModal';
import { DueBadge } from './components/DueBadge';
import { BoardCard, BoardCardActions, ISSUE_DRAG_TYPE } from './components/BoardCard';
import { Glyph, isFaded, issueGlyph, stateGlyph } from './components/Glyph';
import { applyEvent, LiveEvent } from './live';
import { dropPosition } from './board';
import { localToday } from './due';
import { applyTheme, loadTheme, saveTheme, systemQuery, Theme } from './theme';

// Where a card sits on the board: the fields a drag changes.
type CardPlace = Pick<Issue, 'state_id' | 'state_name' | 'state_category' | 'state_color' | 'position'>;
const placeOf = (i: CardPlace): CardPlace => ({
  state_id: i.state_id,
  state_name: i.state_name,
  state_category: i.state_category,
  state_color: i.state_color,
  position: i.position,
});
// The drags of one card still waiting for the server.
type CardMove = { seq: number; inFlight: number; base: CardPlace };

type ViewMode = 'board' | 'list' | 'backlog' | 'cycles' | 'timeline';

export function App() {
  const [booting, setBooting] = useState(true);
  const [hasUsers, setHasUsers] = useState(false);
  const [user, setUser] = useState<User | null>(null);
  const [theme, setTheme] = useState<Theme>(loadTheme);

  const [projects, setProjects] = useState<Project[]>([]);
  const [activeKey, setActiveKey] = useState<string>('');
  const [states, setStates] = useState<WorkflowState[]>([]);
  const [labels, setLabels] = useState<Label[]>([]);
  const [cycles, setCycles] = useState<Cycle[]>([]);
  const [users, setUsers] = useState<User[]>([]);
  const [issues, setIssues] = useState<Issue[]>([]);

  const [view, setView] = useState<ViewMode>('board');
  const [filterCycle, setFilterCycle] = useState<string>('');
  const [filterAssignee, setFilterAssignee] = useState<string>('');
  // Issue query filter (#17): the text being typed, the query applied, the IDs
  // of the issues it matches (null: no filter), and the server's error if any.
  const [queryDraft, setQueryDraft] = useState('');
  const [query, setQuery] = useState('');
  // The matching IDs and the project and query they were computed for; IDs for
  // another project or query are not used (see filteredIssues).
  const [queryMatch, setQueryMatch] = useState<{ key: string; query: string; ids: Set<string> } | null>(null);
  const [queryError, setQueryError] = useState('');
  const [savedFilters, setSavedFilters] = useState<SavedFilter[]>([]);
  const [selectedIssueRef, setSelectedIssueRef] = useState<string | null>(null);
  const [focusedIdx, setFocusedIdx] = useState<number>(0);
  const [moveError, setMoveError] = useState(''); // why the last board move was refused
  const [createError, setCreateError] = useState(''); // why New issue or New project was refused
  const [cycleError, setCycleError] = useState(''); // why Create cycle was refused (a taken name, say)
  const [creating, setCreating] = useState(false);
  const creatingRef = useRef(false);
  const [moveNote, setMoveNote] = useState(''); // read out after a keyboard move
  // The card a keyboard move is carrying: moving it to another column mounts it
  // anew and focus falls to the body, so focus is put back on it. Any click or
  // focus elsewhere ends that.
  const refocusId = useRef<string | null>(null);
  const moveSeq = useRef(new Map<string, CardMove>()); // issue ID -> its drags in flight
  // issue ID -> its timeline date changes in flight: only the latest one's
  // reply is applied (with quick key presses an earlier reply can arrive
  // last), and base holds the dates the server last confirmed, which a
  // refusal puts back.
  // latestRefused: the latest change was refused, so an earlier one saved
  // after it decides the dates.
  const dateSeq = useRef(
    new Map<string, { seq: number; inFlight: number; latestRefused?: boolean; base: Pick<Issue, 'start_date' | 'due_date'> }>()
  );
  const [sseConnected, setSseConnected] = useState(false);
  const [lastEvent, setLastEvent] = useState<LiveEvent | null>(null);

  // Modals
  const [inboxOpen, setInboxOpen] = useState(false);
  const [notifications, setNotifications] = useState<Notification[]>([]);
  const [unreadCount, setUnreadCount] = useState(0);
  const notificationsRef = useRef(notifications); // for the SSE handler
  notificationsRef.current = notifications;
  const [cmdOpen, setCmdOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [newProjectOpen, setNewProjectOpen] = useState(false);
  const [newIssueOpen, setNewIssueOpen] = useState(false);
  const [newIssueDefaultState, setNewIssueDefaultState] = useState<string>('');

  // Quick create states
  const [projKey, setProjKey] = useState('');
  const [projName, setProjName] = useState('');
  const [projDesc, setProjDesc] = useState('');

  const [issTitle, setIssTitle] = useState('');
  const [issDesc, setIssDesc] = useState('');
  const [issPrio, setIssPrio] = useState(0);
  const [issAssignee, setIssAssignee] = useState('');
  const [issCycle, setIssCycle] = useState('');
  const [issDue, setIssDue] = useState('');

  const [cycleName, setCycleName] = useState('');
  const [cycleStart, setCycleStart] = useState('');
  const [cycleEnd, setCycleEnd] = useState('');

  const inviteCode = useMemo(() => {
    const m = window.location.pathname.match(/^\/invite\/([a-zA-Z0-9]+)$/);
    return m ? m[1] : null;
  }, []);

  useEffect(() => {
    applyTheme(theme);
    saveTheme(theme);
    if (theme !== 'system' || typeof window.matchMedia !== 'function') return;
    // System: follow the OS when it switches while the page is open.
    const mq = window.matchMedia(systemQuery);
    const follow = () => applyTheme('system');
    mq.addEventListener?.('change', follow);
    return () => mq.removeEventListener?.('change', follow);
  }, [theme]);

  useEffect(() => {
    api
      .authStatus()
      .then((s) => {
        setHasUsers(s.has_users);
        setUser(s.user);
      })
      .finally(() => setBooting(false));
  }, []);

  // loadWorkspace reads the active project through a ref, so it never changes:
  // depending on activeKey made the effect below load everything twice (#39).
  // Each call has a number; a call that a newer one has overtaken drops its
  // results instead of overwriting newer state.
  const activeKeyRef = useRef(activeKey);
  activeKeyRef.current = activeKey;
  const loadSeq = useRef(0);
  const loadWorkspace = useCallback(async (preferredKey?: string) => {
    const seq = ++loadSeq.current;
    // A load that overtakes this one (an SSE reload) must keep the chosen project.
    if (preferredKey) activeKeyRef.current = preferredKey;
    const [projs, team] = await Promise.all([api.listProjects(), api.listUsers()]);
    if (seq !== loadSeq.current) return;
    setProjects(projs);
    setUsers(team);

    const current = activeKeyRef.current;
    const targetKey =
      preferredKey ||
      (projs.some((p) => p.key === current) ? current : projs[0]?.key || '');

    if (!targetKey) {
      setActiveKey('');
      setStates([]);
      setLabels([]);
      setCycles([]);
      setIssues([]);
      return;
    }

    setActiveKey(targetKey);
    activeKeyRef.current = targetKey;
    const [bundle, projIssues] = await Promise.all([
      api.getProjectBundle(targetKey),
      api.listIssues({ project: targetKey, summary: '1' }), // the drawer loads descriptions
    ]);
    if (seq !== loadSeq.current) return;
    setStates(bundle.states);
    setLabels(bundle.labels);
    setCycles(bundle.cycles);
    setIssues(projIssues);
  }, []);

  useEffect(() => {
    if (user) {
      void loadWorkspace();
    }
  }, [user, loadWorkspace]);

  // Refs let the long-lived SSE handler see current state without reconnecting.
  const issuesRef = useRef(issues);
  issuesRef.current = issues;
  const projectIdRef = useRef('');
  projectIdRef.current = projects.find((p) => p.key === activeKey)?.id ?? '';
  const loadWorkspaceRef = useRef(loadWorkspace);
  loadWorkspaceRef.current = loadWorkspace;

  // The inbox loads with the user and again after a lost stream reconnects.
  // IDs of live notifications that arrived while a load is in flight; the answer may predate them.
  // Only the latest load applies its answer.
  const liveDuringLoad = useRef<Set<string> | null>(null);
  const inboxSeq = useRef(0);
  const loadInbox = useCallback(() => {
    const seq = ++inboxSeq.current;
    liveDuringLoad.current ??= new Set();
    api.listNotifications().then(
      (l) => {
        if (seq !== inboxSeq.current) return;
        const live = liveDuringLoad.current ?? new Set<string>();
        liveDuringLoad.current = null;
        // The live extras as they are now: an issue.deleted or a mark-read since they arrived is applied.
        const extra = notificationsRef.current.filter((n) => live.has(n.id) && !l.notifications.some((x) => x.id === n.id));
        notificationsRef.current = [...extra, ...l.notifications];
        setNotifications(notificationsRef.current);
        setUnreadCount(l.unread_count + extra.filter((n) => !n.read_at).length);
      },
      () => {
        if (seq === inboxSeq.current) liveDuringLoad.current = null; // the board works without it
      }
    );
  }, []);
  useEffect(() => {
    if (user) loadInbox();
  }, [user, loadInbox]);

  // Small refetch for counters (sidebar open counts, cycle progress); never the issue list.
  const refreshMeta = useCallback(async () => {
    const key = activeKeyRef.current;
    const [projs, bundle] = await Promise.all([
      api.listProjects(),
      key ? api.getProjectBundle(key) : Promise.resolve(null),
    ]);
    setProjects(projs);
    if (bundle && key === activeKeyRef.current) {
      setStates(bundle.states);
      setLabels(bundle.labels);
      setCycles(bundle.cycles);
    }
  }, []);

  // Real-time SSE live sync: patch only the affected cards.
  useEffect(() => {
    if (!user) return;
    const es = new EventSource('/api/events');
    let lostConnection = false;
    let metaTimer: ReturnType<typeof setTimeout> | undefined;
    let reloadTimer: ReturnType<typeof setTimeout> | undefined;
    const debounce = (timer: typeof metaTimer, fn: () => void) => {
      clearTimeout(timer);
      return setTimeout(fn, 300);
    };

    es.addEventListener('connected', () => {
      setSseConnected(true);
      // Events may have been missed while disconnected: resync once.
      if (lostConnection) {
        void loadWorkspaceRef.current();
        loadInbox();
      }
      lostConnection = false;
    });
    es.onmessage = (msg) => {
      let ev: LiveEvent;
      try {
        ev = JSON.parse(msg.data);
      } catch {
        return;
      }
      if (ev.type === 'notification.created') {
        const n = ev.payload as Notification;
        // Already listed (a reload after a reconnect got it first): count it once.
        if (notificationsRef.current.some((x) => x.id === n.id)) return;
        notificationsRef.current = [n, ...notificationsRef.current];
        liveDuringLoad.current?.add(n.id);
        setNotifications((prev) => (prev.some((x) => x.id === n.id) ? prev : [n, ...prev]));
        if (!n.read_at) setUnreadCount((c) => c + 1);
        return;
      }
      if (ev.type === 'issue.deleted') {
        // The server deleted its notifications with it.
        const { id } = ev.payload as { id: string };
        const gone = notificationsRef.current.filter((x) => x.issue_id === id);
        if (gone.length > 0) {
          notificationsRef.current = notificationsRef.current.filter((x) => x.issue_id !== id);
          setNotifications((prev) => prev.filter((x) => x.issue_id !== id));
          const unreadGone = gone.filter((x) => !x.read_at).length;
          if (unreadGone > 0) setUnreadCount((c) => Math.max(0, c - unreadGone));
        }
      }
      setLastEvent(ev);
      const res = applyEvent(issuesRef.current, ev, projectIdRef.current);
      if (res.reload) {
        reloadTimer = debounce(reloadTimer, () => void loadWorkspaceRef.current());
        return;
      }
      if (res.issues !== issuesRef.current) {
        issuesRef.current = res.issues;
        setIssues(res.issues);
      }
      for (const ref of res.refetch) {
        void api.getIssue(ref).then((fresh) =>
          setIssues((prev) => prev.map((it) => (it.id === fresh.id ? fresh : it)))
        );
      }
      if (res.refreshMeta) metaTimer = debounce(metaTimer, () => void refreshMeta());
    };
    es.onerror = () => {
      lostConnection = true;
      setSseConnected(false);
    };
    return () => {
      clearTimeout(metaTimer);
      clearTimeout(reloadTimer);
      es.close();
      setSseConnected(false);
    };
  }, [user, refreshMeta, loadInbox]);

  // The query filter asks the server which issues match: at once when the
  // project or query changes, and again (debounced) when the issues change,
  // so live updates stay filtered.
  const lastQueryAsked = useRef('');
  useEffect(() => {
    const params = activeKey ? queryFilterParams(activeKey, query) : null;
    if (!params) {
      setQueryMatch(null);
      setQueryError('');
      lastQueryAsked.current = '';
      return;
    }
    const asked = activeKey + '\n' + query;
    const changed = asked !== lastQueryAsked.current;
    if (changed) setQueryError(''); // an error was about the previous query
    const delay = changed ? 0 : 250;
    lastQueryAsked.current = asked;
    let stale = false;
    const timer = setTimeout(() => {
      api
        .listIssues({ ...params, summary: '1' }) // only the IDs are used
        .then((res) => {
          if (stale) return;
          setQueryMatch({ key: activeKey, query, ids: new Set(res.map((it) => it.id)) });
          setQueryError('');
        })
        .catch((e: Error) => {
          if (stale) return;
          if (e.message.startsWith('validation error: ')) {
            // The query itself is wrong: say why, and filter nothing.
            setQueryMatch(null);
            setQueryError(e.message.replace(/^validation error: /, ''));
          } else {
            // A network or server error: keep the last matches rather than
            // showing every issue under a filter that looks applied.
            setQueryError("Couldn't refresh the filter: " + e.message);
          }
        });
    }, delay);
    return () => {
      stale = true;
      clearTimeout(timer);
    };
  }, [activeKey, query, issues]);

  const reloadFilters = useCallback(() => {
    api
      .listFilters()
      .then(setSavedFilters)
      .catch(() => setSavedFilters([]));
  }, []);
  useEffect(() => {
    if (user) reloadFilters();
  }, [user, reloadFilters]);

  const applyQuery = (q: string) => {
    setQueryDraft(q);
    setQuery(q.trim());
    if (q.trim() && view === 'cycles') setView('list'); // cycles view shows no issues
  };

  const saveCurrentQuery = async () => {
    const name = window.prompt('Name this filter', '');
    if (!name?.trim()) return;
    try {
      await api.createFilter(name, query);
      reloadFilters();
    } catch (e) {
      window.alert((e as Error).message);
    }
  };

  const filteredIssues = useMemo(() => {
    return issues.filter((it) => {
      if (view === 'backlog' && it.state_category !== 'backlog') return false;
      if (filterCycle && it.cycle_id !== filterCycle) return false;
      if (filterAssignee && it.assignee_id !== filterAssignee) return false;
      if (query) {
        // Until matches for this project and query arrive, show nothing
        // rather than issues the filter may exclude.
        if (!queryMatch || queryMatch.key !== activeKey || queryMatch.query !== query) return !!queryError;
        if (!queryMatch.ids.has(it.id)) return false;
      }
      return true;
    });
  }, [issues, view, filterCycle, filterAssignee, query, queryMatch, queryError, activeKey]);

  // The issues in the order they are shown: on the board column by column,
  // each top to bottom; elsewhere the list order. j/k and Enter follow it.
  const navIssues = useMemo(
    () =>
      view === 'cycles' || view === 'timeline'
        ? [] // no list to walk: cycles show no issues, timeline bars take Tab
        : view === 'board'
          ? states.flatMap((st) =>
              filteredIssues.filter((i) => i.state_id === st.id).sort((a, b) => a.position - b.position)
            )
          : filteredIssues,
    [view, states, filteredIssues]
  );

  // A refusal belongs to the dialog it was shown in.
  useEffect(() => setCreateError(''), [newIssueOpen, newProjectOpen]);

  // A refused move belongs to the project it happened in.
  useEffect(() => {
    setMoveError('');
    setMoveNote('');
  }, [activeKey]);

  // When a filter or an update leaves fewer issues, keep the highlight on one.
  useEffect(() => {
    setFocusedIdx((i) => Math.min(i, Math.max(0, navIssues.length - 1)));
  }, [navIssues.length]);

  useEffect(() => {
    const id = refocusId.current;
    if (!id) return;
    const el = document.querySelector<HTMLElement>(`[data-issue-id="${id}"]`);
    const lost = !document.activeElement || document.activeElement === document.body;
    if (el && lost) el.focus();
  });
  useEffect(() => {
    const onFocusIn = (e: FocusEvent) => {
      if ((e.target as HTMLElement | null)?.dataset?.issueId !== refocusId.current) refocusId.current = null;
    };
    const onPointerDown = () => (refocusId.current = null);
    document.addEventListener('focusin', onFocusIn);
    document.addEventListener('pointerdown', onPointerDown);
    return () => {
      document.removeEventListener('focusin', onFocusIn);
      document.removeEventListener('pointerdown', onPointerDown);
    };
  }, []);

  // Linear-style global keyboard shortcuts
  useEffect(() => {
    if (!user) return;
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const inInput =
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT' ||
          target.isContentEditable);
      // Enter on a focused button or link belongs to that control.
      const onControl = target && (target.tagName === 'BUTTON' || target.tagName === 'A');

      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setCmdOpen((v) => !v);
        return;
      }
      // Ctrl+C copies, Alt+J types a letter: the bare-key shortcuts below
      // leave keys pressed with a modifier alone.
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (inInput || cmdOpen || settingsOpen || newIssueOpen || newProjectOpen || selectedIssueRef) {
        return;
      }
      // The Inbox hides the board, so moving through it there would be blind.
      const boardShown = !inboxOpen;

      if (e.key === '/') {
        e.preventDefault();
        setCmdOpen(true);
      } else if (e.key.toLowerCase() === 'c' && activeKey) {
        e.preventDefault();
        setNewIssueDefaultState('');
        setNewIssueOpen(true);
      } else if (boardShown && (e.key === 'j' || e.key === 'k') && navIssues.length > 0) {
        e.preventDefault();
        const next = e.key === 'j' ? Math.min(navIssues.length - 1, focusedIdx + 1) : Math.max(0, focusedIdx - 1);
        setFocusedIdx(next);
        // Move real focus too, so the card shows the focus ring and a screen
        // reader says which card it is.
        document.querySelector<HTMLElement>(`[data-issue-id="${navIssues[next].id}"]`)?.focus();
      } else if (boardShown && e.key === 'Enter' && !onControl && navIssues[focusedIdx]) {
        e.preventDefault();
        setSelectedIssueRef(navIssues[focusedIdx].identifier);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [
    user,
    activeKey,
    cmdOpen,
    settingsOpen,
    newIssueOpen,
    newProjectOpen,
    selectedIssueRef,
    inboxOpen,
    navIssues,
    focusedIdx,
  ]);

  // Board cards get one stable actions object, so memo can skip the cards a
  // live event did not change; it calls the latest handlers (set below).
  const cardHandlers = useRef<BoardCardActions | null>(null);
  const cardActions = useMemo<BoardCardActions>(
    () => ({
      open: (ident) => cardHandlers.current?.open(ident),
      focus: (id) => cardHandlers.current?.focus(id),
      keys: (e, iss) => cardHandlers.current?.keys(e, iss),
      drop: (ident, stateId, target) => cardHandlers.current?.drop(ident, stateId, target),
    }),
    []
  );

  if (booting) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-bg text-muted t-body">
        Loading Velo...
      </div>
    );
  }

  if (!user || inviteCode) {
    return (
      <AuthScreen
        hasUsers={hasUsers}
        inviteCode={inviteCode}
        onAuthenticated={(u) => {
          setHasUsers(true);
          setUser(u);
        }}
      />
    );
  }

  const currentProject = projects.find((p) => p.key === activeKey) ?? null;

  const markRead = (ids: string[] | 'all') => {
    const now = new Date().toISOString();
    const marked = new Set(notifications.filter((n) => !n.read_at && (ids === 'all' || ids.includes(n.id))).map((n) => n.id));
    setNotifications((prev) => prev.map((n) => (marked.has(n.id) && !n.read_at ? { ...n, read_at: now } : n)));
    api.markNotificationsRead(ids === 'all' ? { all: true } : { ids }).then(
      (r) => setUnreadCount(r.unread_count),
      (e: Error) => {
        // Undo, so the list agrees with the badge again.
        setNotifications((prev) => prev.map((n) => (marked.has(n.id) && n.read_at === now ? { ...n, read_at: undefined } : n)));
        window.alert(e.message);
      }
    );
  };

  const openNotification = async (n: Notification) => {
    if (!n.read_at) markRead([n.id]);
    // The drawer shows the active project's states and labels: switch first.
    if (n.project_key !== activeKey) await loadWorkspace(n.project_key);
    setSelectedIssueRef(n.identifier);
  };

  const changeView = (v: ViewMode) => {
    setInboxOpen(false);
    setMoveError('');
    setView(v);
  };

  // createOnce sends New issue or New project: one try at a time (a second
  // click or Enter while one is on its way does nothing), and a refusal is
  // shown in the dialog, which stays open with what was typed.
  // Only the create request belongs in it: what runs after a create that went
  // through must not be shown as a refusal.
  const createOnce = async <T,>(send: () => Promise<T>): Promise<T | undefined> => {
    if (creatingRef.current) return;
    creatingRef.current = true;
    setCreating(true);
    setCreateError('');
    try {
      return await send();
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : String(err));
    } finally {
      creatingRef.current = false;
      setCreating(false);
    }
  };

  const handleCreateProject = async (e: React.FormEvent) => {
    e.preventDefault();
    const p = await createOnce(() => api.createProject(projKey, projName, projDesc));
    if (!p) return;
    setProjKey('');
    setProjName('');
    setProjDesc('');
    setNewProjectOpen(false);
    // The project exists now; if this load fails, the reload on its SSE event shows it.
    loadWorkspace(p.key).catch((err) => console.error(err));
  };

  const handleCreateIssue = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeKey || !issTitle.trim()) return;
    const created = await createOnce(() =>
      api.createIssue({
        project_ref: activeKey,
        title: issTitle.trim(),
        description: issDesc,
        state_id: newIssueDefaultState || undefined,
        priority: issPrio,
        assignee_id: issAssignee || undefined,
        cycle_id: issCycle || filterCycle || undefined,
        due_date: issDue || undefined,
      })
    );
    if (!created) return;
    setIssTitle('');
    setIssDesc('');
    setIssPrio(0);
    setIssDue('');
    setNewIssueOpen(false);
    // Show it now; the matching SSE event (issue.created) is an idempotent upsert.
    setIssues(applyEvent(issuesRef.current, { type: 'issue.created', payload: created }, projectIdRef.current).issues);
  };

  // Dropped on a card (targetIdent): it takes that card's place; on the column: last.
  // If the server refuses, the card goes back and the reason is shown.
  // handleDropOnColumn moves a card and says whether the server took the move
  // and no later move of the card replaced it.
  const handleDropOnColumn = async (issueIdent: string, targetStateId: string, targetIdent?: string) => {
    const before = issuesRef.current.find((it) => it.identifier === issueIdent);
    if (!before) return false; // not a card of this board
    const projectAtDrag = projectIdRef.current;
    setMoveError('');
    // Each drag of a card gets a number; only the latest drag's answer is
    // applied or undone, so an older answer arriving late changes nothing.
    // `base` is the card's place as the server last confirmed it: a refused
    // latest drag goes back there, not to the place an earlier drag (maybe
    // refused too) showed.
    const prevMove = moveSeq.current.get(before.id);
    const move: CardMove = {
      seq: (prevMove?.seq ?? 0) + 1,
      inFlight: (prevMove?.inFlight ?? 0) + 1,
      base: prevMove && prevMove.inFlight > 0 ? prevMove.base : placeOf(before),
    };
    moveSeq.current.set(before.id, move);
    const seq = move.seq;
    const latest = () => moveSeq.current.get(before.id)?.seq === seq;
    const settled = (confirmed?: CardPlace) => {
      const m = moveSeq.current.get(before.id);
      if (!m) return;
      if (confirmed) m.base = confirmed;
      if (--m.inFlight === 0) moveSeq.current.delete(before.id);
    };
    const newPos = dropPosition(
      filteredIssues.filter((i) => i.state_id === targetStateId),
      issueIdent,
      targetIdent
    );

    // Optimistic update
    const targetState = states.find((s) => s.id === targetStateId);
    if (targetState) {
      setIssues((prev) =>
        prev.map((it) =>
          it.identifier === issueIdent
            ? {
                ...it,
                state_id: targetState.id,
                state_name: targetState.name,
                state_category: targetState.category,
                state_color: targetState.color,
                position: newPos,
              }
            : it
        )
      );
    }
    // Reconcile with the server's version; SSE (issue.updated) delivers the same card to other clients.
    try {
      const saved = await api.updateIssue(issueIdent, { state_id: targetStateId, position: newPos });
      const isLatest = latest();
      settled(placeOf(saved));
      if (isLatest) setIssues((prev) => prev.map((it) => (it.id === saved.id ? saved : it)));
      return isLatest; // a later move of the card decides where it ends up
    } catch (err) {
      const why = err instanceof Error ? err.message : String(err);
      const isLatest = latest();
      const base = moveSeq.current.get(before.id)?.base ?? placeOf(before);
      settled();
      // The user has switched project since: nothing to put back or say there.
      if (projectIdRef.current !== projectAtDrag) return false;
      if (!isLatest) {
        // A later drag decides where the card goes; still say this one failed.
        setMoveError(`An earlier move of ${before.identifier} (${before.title}) was refused: ${why}.`);
        return false;
      }
      // Put back only what the drag changed, and only if nothing newer (a
      // live update) replaced the card meanwhile.
      setIssues((prev) =>
        prev.map((it) =>
          it.id === before.id && it.state_id === targetStateId && it.position === newPos ? { ...it, ...base } : it
        )
      );
      setMoveError(`Could not move ${before.identifier} (${before.title}): ${why}. It is back where it was.`);
      return false;
    }
  };

  // changeDates sets an issue's start and due dates from the timeline: shown
  // at once, sent through the API (SSE tells the other viewers), and put
  // back with the server's reason if it refuses.
  const changeDates = async (before: Issue, patch: Partial<Pick<Issue, 'start_date' | 'due_date'>>) => {
    setMoveError('');
    const projectAtChange = projectIdRef.current;
    const prev = dateSeq.current.get(before.id);
    const entry = {
      seq: (prev?.seq ?? 0) + 1,
      inFlight: (prev?.inFlight ?? 0) + 1,
      base: prev && prev.inFlight > 0 ? prev.base : { start_date: before.start_date, due_date: before.due_date },
    };
    dateSeq.current.set(before.id, entry);
    const seq = entry.seq;
    const latest = () => dateSeq.current.get(before.id)?.seq === seq;
    const settled = (confirmed?: Issue) => {
      const e = dateSeq.current.get(before.id);
      if (!e) return;
      if (confirmed) e.base = { start_date: confirmed.start_date, due_date: confirmed.due_date };
      if (--e.inFlight === 0) dateSeq.current.delete(before.id);
    };
    setIssues((prev) => prev.map((it) => (it.id === before.id ? { ...it, ...patch } : it)));
    try {
      const saved = await api.updateIssue(before.identifier, patch);
      const isLatest = latest();
      const e = dateSeq.current.get(before.id);
      // The last reply in, after the latest change was refused: the server
      // now holds this one, and no SSE event may come to say so.
      const lastAfterRefusal = !isLatest && e?.inFlight === 1 && e.latestRefused;
      settled(saved);
      if ((!isLatest && !lastAfterRefusal) || projectIdRef.current !== projectAtChange) return;
      setIssues((prev) => prev.map((it) => (it.id === saved.id ? saved : it)));
      const when = saved.start_date && saved.due_date ? `${saved.start_date} to ${saved.due_date}` : saved.due_date ? `due ${saved.due_date}` : `starts ${saved.start_date}`;
      setMoveNote(`${saved.identifier} now ${when}.`);
    } catch (err) {
      const isLatest = latest();
      const base = dateSeq.current.get(before.id)?.base ?? { start_date: before.start_date, due_date: before.due_date };
      if (isLatest) {
        const e = dateSeq.current.get(before.id);
        if (e) e.latestRefused = true;
      }
      settled();
      if (projectIdRef.current !== projectAtChange) return;
      const why = err instanceof Error ? err.message : String(err);
      if (!isLatest) {
        setMoveError(`An earlier change to the dates of ${before.identifier} (${before.title}) was refused: ${why}.`);
        return;
      }
      const changed = (it: Issue) => Object.entries(patch).every(([k, v]) => it[k as keyof Issue] === v);
      setIssues((prev) =>
        prev.map((it) =>
          it.id === before.id && changed(it) ? { ...it, start_date: base.start_date, due_date: base.due_date } : it
        )
      );
      setMoveError(`Could not change the dates of ${before.identifier} (${before.title}): ${why}. They are back as they were.`);
    }
  };

  // moveByKeyboard moves a card one column left (-1) or right (+1), to the
  // bottom of that column, as a drop on the column does.
  const moveByKeyboard = async (iss: Issue, step: -1 | 1) => {
    const target = states[states.findIndex((st) => st.id === iss.state_id) + step];
    if (!target) return;
    refocusId.current = iss.id;
    setMoveNote('');
    const projectAtMove = projectIdRef.current;
    const moved = await handleDropOnColumn(iss.identifier, target.id);
    // Say nothing in another project the user has switched to meanwhile.
    if (moved && projectIdRef.current === projectAtMove) setMoveNote(`${iss.identifier} moved to ${target.name}.`);
  };

  // cardKeys: Enter or Space on a focused card or row opens that issue (not
  // the highlighted one, which a live update may have shifted); on the board,
  // Shift+Left and Shift+Right move the card a column.
  const cardKeys = (e: React.KeyboardEvent, iss: Issue, onBoard: boolean) => {
    if (e.ctrlKey || e.metaKey || e.altKey || selectedIssueRef) return;
    if (e.key === ' ' || e.key === 'Enter') {
      e.preventDefault();
      e.stopPropagation(); // the window's Enter shortcut would open the highlighted issue
      setSelectedIssueRef(iss.identifier);
    } else if (onBoard && e.shiftKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
      e.preventDefault();
      void moveByKeyboard(iss, e.key === 'ArrowLeft' ? -1 : 1);
    }
  };

  // Set during render (safe while the app uses no transitions or deferred
  // values: no render is thrown away); cards call it only from events.
  cardHandlers.current = {
    open: (ident) => setSelectedIssueRef(ident),
    focus: (id) => setFocusedIdx(navIssues.findIndex((n) => n.id === id)),
    keys: (e, iss) => cardKeys(e, iss, true),
    drop: (ident, stateId, target) => void handleDropOnColumn(ident, stateId, target),
  };

  const handleCreateCycle = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeKey || !cycleName.trim()) return;
    setCycleError('');
    try {
      await api.createCycle(activeKey, {
        name: cycleName.trim(),
        description: '',
        start_date: cycleStart,
        end_date: cycleEnd,
        status: 'active',
      });
    } catch (err) {
      setCycleError(err instanceof Error ? err.message : String(err)); // the draft stays, to fix and retry
      return;
    }
    setCycleName('');
    setCycleStart('');
    setCycleEnd('');
    await loadWorkspace(activeKey);
  };

  const today = localToday(); // read on every render, as the cards were before memo

  return (
    <div className="h-screen flex bg-bg text-fg overflow-hidden">
      {/* Sidebar */}
      <aside className="w-60 shrink-0 bg-surface flex flex-col">
        <div className="px-4 h-14 flex items-center justify-between border-b border-line">
          <div className="flex items-center gap-2">
            <span className="t-section">Velo</span>
            <span
              title={sseConnected ? 'Real-time SSE connected' : 'Reconnecting...'}
              className="t-meta inline-flex items-center gap-1"
            >
              <Glyph kind={sseConnected ? 'done' : 'running'} />
              {sseConnected ? 'Live' : 'Reconnecting'}
            </span>
          </div>
          <button
            onClick={() => setCmdOpen(true)}
            title="Command Palette (Cmd+K)"
            className="btn flex items-center gap-1 px-2 py-1 t-meta cursor-pointer"
          >
            <Search className="w-3 h-3" />
            <span>⌘K</span>
          </button>
        </div>

        {/* Projects */}
        <div className="p-3 flex-1 overflow-y-auto space-y-6">
          <button
            onClick={() => setInboxOpen(true)}
            aria-current={inboxOpen ? 'page' : undefined}
            className={`w-full flex items-center justify-between px-2 py-1.5 rounded t-table cursor-pointer ${
              inboxOpen ? 'bg-raised text-strong' : 'text-fg hover:bg-raised'
            }`}
          >
            <span className="flex items-center gap-2">
              <Bell className="w-3.5 h-3.5 text-muted" aria-hidden /> Inbox
            </span>
            {unreadCount > 0 && (
              <span className="min-w-5 px-1.5 rounded bg-invert text-on-invert t-meta text-center" aria-label={`${unreadCount} unread`}>
                {unreadCount}
              </span>
            )}
          </button>
          <div>
            <div className="flex items-center justify-between px-2 mb-1">
              <span className="t-meta">Projects</span>
              <button
                onClick={() => setNewProjectOpen(true)}
                className="btn p-1 text-muted cursor-pointer"
                title="Create project"
                aria-label="New project"
              >
                <Plus className="w-3.5 h-3.5" />
              </button>
            </div>
            <div className="space-y-0.5">
              {projects.map((p) => (
                <button
                  key={p.id}
                  onClick={() => {
                    setFilterCycle('');
                    setInboxOpen(false);
                    void loadWorkspace(p.key);
                  }}
                  aria-current={p.key === activeKey ? 'true' : undefined}
                  className={`w-full flex items-center justify-between px-2 py-1.5 rounded t-table cursor-pointer ${
                    p.key === activeKey ? 'bg-raised text-strong' : 'text-fg hover:bg-raised'
                  }`}
                >
                  <div className="flex items-center gap-2 truncate">
                    <span className="t-meta">{p.key}</span>
                    <span className="truncate">{p.name}</span>
                  </div>
                  <span className="t-meta text-right">{p.open_issue_count}</span>
                </button>
              ))}
            </div>
          </div>

          {currentProject && (
            <div>
              <span className="block px-2 mb-1 t-meta">Views</span>
              <div className="space-y-0.5">
                {[
                  { id: 'board' as const, label: 'Board', icon: LayoutGrid },
                  { id: 'list' as const, label: 'All issues', icon: List },
                  { id: 'backlog' as const, label: 'Backlog', icon: Inbox },
                  { id: 'cycles' as const, label: 'Cycles', icon: Timer },
                  { id: 'timeline' as const, label: 'Timeline', icon: GanttChart },
                ].map((item) => {
                  const Icon = item.icon;
                  return (
                    <button
                      key={item.id}
                      onClick={() => changeView(item.id)}
                      aria-current={!inboxOpen && view === item.id ? 'page' : undefined}
                      className={`w-full flex items-center gap-2 px-2 py-1.5 rounded t-table cursor-pointer ${
                        !inboxOpen && view === item.id ? 'bg-raised text-strong' : 'text-fg hover:bg-raised'
                      }`}
                    >
                      <Icon className="w-3.5 h-3.5 text-muted" />
                      <span>{item.label}</span>
                    </button>
                  );
                })}
              </div>
            </div>
          )}

          {currentProject && savedFilters.length > 0 && (
            <div>
              <span className="block px-2 mb-1 t-meta">Saved filters</span>
              <div className="space-y-0.5">
                {savedFilters.map((f) => (
                  <div
                    key={f.id}
                    className={`group w-full flex items-center gap-2 px-2 py-1.5 rounded t-table ${
                      query === f.query ? 'bg-raised text-strong' : 'text-fg hover:bg-raised'
                    }`}
                  >
                    <button
                      onClick={() => applyQuery(f.query)}
                      title={f.query}
                      className="flex items-center gap-2 min-w-0 flex-1 text-left cursor-pointer"
                    >
                      <Bookmark className="w-3.5 h-3.5 shrink-0 text-muted" />
                      <span className="truncate">{f.name}</span>
                    </button>
                    <button
                      onClick={() => {
                        const name = window.prompt('Rename filter', f.name);
                        if (!name?.trim() || name === f.name) return;
                        api.updateFilter(f.id, { name }).then(reloadFilters, (e: Error) => window.alert(e.message));
                      }}
                      title="Rename"
                      aria-label={`Rename filter ${f.name}`}
                      className="opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 focus:opacity-100 text-muted hover:text-strong cursor-pointer"
                    >
                      <Pencil className="w-3 h-3" />
                    </button>
                    <button
                      onClick={() => {
                        if (!window.confirm(`Delete the filter "${f.name}"?`)) return;
                        api.deleteFilter(f.id).then(reloadFilters, (e: Error) => window.alert(e.message));
                      }}
                      title="Delete"
                      aria-label={`Delete filter ${f.name}`}
                      className="opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 focus:opacity-100 text-muted hover:text-strong cursor-pointer"
                    >
                      <Trash2 className="w-3 h-3" />
                    </button>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>

        {/* Footer */}
        <div className="p-3 space-y-1">
          <button
            onClick={() => setSettingsOpen(true)}
            title="Settings, tokens and MCP"
            className="btn w-full flex items-center gap-2 px-2 py-1.5 t-table text-left cursor-pointer"
          >
            <Settings className="w-3.5 h-3.5 text-muted" aria-hidden /> Settings
          </button>
          <div className="flex items-center justify-between px-2 pt-1 t-table text-muted">
            <span className="truncate text-fg">{user.name}</span>
            <div className="flex items-center gap-1" role="group" aria-label="Theme">
              {(
                [
                  ['system', Monitor, 'System theme'],
                  ['light', Sun, 'Light theme'],
                  ['dark', Moon, 'Dark theme'],
                ] as const
              ).map(([t, Icon, label]) => (
                <button
                  key={t}
                  onClick={() => setTheme(t)}
                  title={label}
                  aria-label={label}
                  aria-pressed={theme === t}
                  className={`p-1 rounded cursor-pointer ${
                    theme === t ? 'bg-raised text-strong' : 'hover:bg-raised'
                  }`}
                >
                  <Icon className="w-3.5 h-3.5" />
                </button>
              ))}
              <button
                onClick={() => void api.logout().then(() => setUser(null), (e: Error) => window.alert(e.message))}
                title="Sign out"
                className="btn p-1 cursor-pointer"
              >
                <LogOut className="w-3.5 h-3.5" />
              </button>
            </div>
          </div>
        </div>
      </aside>

      {/* Main Content */}
      <main className="flex-1 flex flex-col min-w-0">
        {inboxOpen ? (
          <InboxView
            notifications={notifications}
            unreadCount={unreadCount}
            onOpen={openNotification}
            onMarkAllRead={() => markRead('all')}
          />
        ) : !currentProject ? (
          <div className="flex-1 flex flex-col items-center justify-center p-8 text-center">
            <h2 className="t-section mb-2">Create your first project</h2>
            <p className="t-body text-muted max-w-sm mb-6">
              Projects group issues with automatic identifiers like DEV-1, default Kanban states, and instant MCP access.
            </p>
            <button
              onClick={() => setNewProjectOpen(true)}
              className="btn-primary px-4 py-2 t-body font-medium cursor-pointer"
            >
              New project
            </button>
          </div>
        ) : (
          <>
            {/* Top Bar */}
            <header className="h-14 shrink-0 px-6 bg-surface border-b border-line flex items-center justify-between gap-4">
              <div className="flex items-center gap-3 min-w-0">
                <h1 className="t-section truncate">{currentProject.name}</h1>
                <select
                  aria-label="Cycle filter"
                  value={filterCycle}
                  onChange={(e) => setFilterCycle(e.target.value)}
                  className="input t-table px-2 py-1"
                >
                  <option value="">All cycles</option>
                  {cycles.map((c) => (
                    <option key={c.id} value={c.id}>
                      Cycle: {c.name}
                    </option>
                  ))}
                </select>
                <select
                  aria-label="Assignee filter"
                  value={filterAssignee}
                  onChange={(e) => setFilterAssignee(e.target.value)}
                  className="input t-table px-2 py-1"
                >
                  <option value="">All assignees</option>
                  {assignableUsers(users, filterAssignee).map((u) => (
                    <option key={u.id} value={u.id}>
                      {u.name}
                    </option>
                  ))}
                </select>
                <div className="relative flex items-center min-w-0" title={queryError || 'e.g. assignee:me is:open label:bug priority:>=high'}>
                  <Filter className="absolute left-2 w-3 h-3 text-muted" />
                  <input
                    value={queryDraft}
                    onChange={(e) => setQueryDraft(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') applyQuery(queryDraft);
                      if (e.key === 'Escape') applyQuery('');
                    }}
                    onBlur={() => queryDraft.trim() !== query && applyQuery(queryDraft)}
                    placeholder="Filter: assignee:me is:open"
                    aria-label="Filter issues"
                    aria-invalid={!!queryError}
                    aria-describedby={queryError ? 'query-error' : undefined}
                    className="input w-64 t-table pl-6 pr-6 py-1"
                  />
                  {queryDraft && (
                    <button
                      onClick={() => applyQuery('')}
                      title="Clear filter"
                      className="absolute right-1.5 text-muted hover:text-strong cursor-pointer"
                    >
                      <X className="w-3 h-3" />
                    </button>
                  )}
                </div>
                {queryError ? (
                  <span
                    id="query-error"
                    role="status"
                    className="t-meta text-fg inline-flex items-center gap-1 truncate max-w-xs"
                    title={queryError}
                  >
                    <Glyph kind="stopped" />
                    <span className="truncate">{queryError}</span>
                  </span>
                ) : (
                  query &&
                  !savedFilters.some((f) => f.query === query) && (
                    <button
                      onClick={() => void saveCurrentQuery()}
                      title="Save this filter"
                      className="btn flex items-center gap-1 px-2 py-1 t-meta cursor-pointer shrink-0"
                    >
                      <Bookmark className="w-3 h-3" /> Save
                    </button>
                  )
                )}
              </div>

              <button
                onClick={() => {
                  setNewIssueDefaultState('');
                  setNewIssueOpen(true);
                }}
                aria-label="New issue"
                aria-keyshortcuts="C"
                className="btn-primary flex items-center gap-2 px-3 py-1.5 t-table font-medium shrink-0 cursor-pointer"
              >
                <Plus className="w-3.5 h-3.5" aria-hidden /> New issue
                <kbd className="ml-1 text-invert-muted t-meta">C</kbd>
              </button>
            </header>

            {moveError && (
              <div role="alert" className="mx-6 mt-4 px-3 py-2 rounded bg-raised flex items-start gap-2 t-table text-fg">
                <Glyph kind="stopped" className="mt-1" />
                <span className="flex-1">{moveError}</span>
                <button onClick={() => setMoveError('')} className="btn px-2 t-meta cursor-pointer">
                  Dismiss
                </button>
              </div>
            )}

            <div aria-live="polite" className="sr-only">
              {moveNote}
            </div>

            {/* View Body */}
            {view === 'board' && (
              <div className="flex-1 overflow-x-auto p-6">
                <div className="flex gap-4 h-full min-w-max">
                  {states.map((st) => {
                    const colIssues = filteredIssues
                      .filter((i) => i.state_id === st.id)
                      .sort((a, b) => a.position - b.position);
                    return (
                      <div
                        key={st.id}
                        role="region"
                        aria-label={`${st.name} column`}
                        onDragOver={(e) => e.preventDefault()}
                        onDrop={(e) => {
                          e.preventDefault();
                          const ident = e.dataTransfer.getData(ISSUE_DRAG_TYPE);
                          if (ident) void handleDropOnColumn(ident, st.id);
                        }}
                        className="w-72 flex flex-col rounded-lg bg-raised/40"
                      >
                        <div className="px-3 py-2 flex items-center gap-2 t-table text-muted">
                          <Glyph kind={stateGlyph(st.category, st.name)} />
                          <span className="flex-1 truncate">{st.name}</span>
                          <span className="text-dim text-right">{colIssues.length}</span>
                          <button
                            onClick={() => {
                              setNewIssueDefaultState(st.id);
                              setNewIssueOpen(true);
                            }}
                            title={`New issue in ${st.name}`}
                            aria-label={`New issue in ${st.name}`}
                            className="btn p-1 text-muted cursor-pointer"
                          >
                            <Plus className="w-3.5 h-3.5" />
                          </button>
                        </div>

                        <div className="flex-1 overflow-y-auto px-2 pt-1 pb-2 space-y-2">
                          {colIssues.map((iss) => (
                            <BoardCard
                              key={iss.id}
                              iss={iss}
                              stateId={st.id}
                              focused={navIssues[focusedIdx]?.id === iss.id}
                              today={today}
                              actions={cardActions}
                            />
                          ))}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            {(view === 'list' || view === 'backlog') && (
              <div className="flex-1 overflow-y-auto">
                {filteredIssues.length === 0 ? (
                  <div className="py-16 text-center t-body text-muted">
                    No issues in this view. Press <kbd className="px-1.5 rounded bg-raised text-fg">C</kbd> to create one.
                  </div>
                ) : (
                  <div className="divide-y divide-line bg-surface">
                    {filteredIssues.map((iss, idx) => {
                      const prio = getPriorityMeta(iss.priority);
                      const focused = idx === focusedIdx;
                      const faded = isFaded(iss);
                      return (
                        <div
                          key={iss.id}
                          data-issue-id={iss.id}
                          role="button"
                          tabIndex={0}
                          aria-label={`${iss.identifier} ${iss.title}`}
                          onFocus={() => setFocusedIdx(idx)}
                          onKeyDown={(e) => cardKeys(e, iss, false)}
                          onClick={() => {
                            setFocusedIdx(idx);
                            setSelectedIssueRef(iss.identifier);
                          }}
                          className={`group flex items-center justify-between gap-4 px-6 py-2 t-table cursor-pointer ${
                            focused ? 'bg-raised' : 'hover:bg-raised'
                          }`}
                        >
                          <div className="flex items-center gap-3 min-w-0">
                            <span className="w-14 shrink-0 text-muted">{prio.short}</span>
                            <span className="w-16 shrink-0 text-muted">{iss.identifier}</span>
                            <span className={`truncate ${faded ? 'text-dim' : 'text-fg'}`}>{iss.title}</span>
                            {iss.labels.map((lb) => (
                              <span
                                key={lb.id}
                                className={`px-1.5 rounded t-meta text-fg shrink-0 ${focused ? 'bg-surface' : 'bg-raised group-hover:bg-surface'}`}
                              >
                                {lb.name}
                              </span>
                            ))}
                          </div>
                          <div className="flex items-center gap-4 shrink-0 text-muted">
                            <DueBadge issue={iss} />
                            {iss.cycle_name && <span>{iss.cycle_name}</span>}
                            <span className="w-24 text-right truncate">{iss.assignee_name || 'Unassigned'}</span>
                            {issueGlyph(iss) === 'blocked' && (
                              <span className="inline-flex items-center gap-1" title="Blocked by an unfinished issue">
                                <Glyph kind="blocked" />
                                Blocked
                              </span>
                            )}
                            <span className="w-28 inline-flex items-center justify-end gap-1">
                              <Glyph kind={stateGlyph(iss.state_category, iss.state_name)} />
                              <span className="truncate">{iss.state_name}</span>
                            </span>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}

            {view === 'timeline' && (
              <TimelineView
                issues={filteredIssues}
                cycles={cycles}
                today={today}
                onOpen={(iss) => setSelectedIssueRef(iss.identifier)}
                onChangeDates={changeDates}
                onNote={(text) => {
                  setMoveNote('');
                  setTimeout(() => setMoveNote(text)); // the same note twice is read out twice
                }}
              />
            )}

            {view === 'cycles' && (
              <CyclesView
                cycles={cycles}
                cycleName={cycleName}
                setCycleName={setCycleName}
                cycleStart={cycleStart}
                setCycleStart={setCycleStart}
                cycleEnd={cycleEnd}
                setCycleEnd={setCycleEnd}
                handleCreateCycle={handleCreateCycle}
                createError={cycleError}
                filterCycle={filterCycle}
                setFilterCycle={setFilterCycle}
                onOpenBoard={() => setView('board')}
              />
            )}
          </>
        )}
      </main>

      {/* Quick Create Project Modal */}
      {newProjectOpen && (
        <NewProjectModal
          projKey={projKey}
          setProjKey={setProjKey}
          projName={projName}
          setProjName={setProjName}
          projDesc={projDesc}
          setProjDesc={setProjDesc}
          handleCreateProject={handleCreateProject}
          error={createError}
          busy={creating}
          setNewProjectOpen={setNewProjectOpen}
        />
      )}

      {/* Quick Create Issue Modal */}
      {newIssueOpen && (
        <NewIssueModal
          activeKey={activeKey}
          users={users}
          cycles={cycles}
          issTitle={issTitle}
          setIssTitle={setIssTitle}
          issDesc={issDesc}
          setIssDesc={setIssDesc}
          issPrio={issPrio}
          setIssPrio={setIssPrio}
          issAssignee={issAssignee}
          setIssAssignee={setIssAssignee}
          issCycle={issCycle}
          setIssCycle={setIssCycle}
          issDue={issDue}
          setIssDue={setIssDue}
          handleCreateIssue={handleCreateIssue}
          error={createError}
          busy={creating}
          setNewIssueOpen={setNewIssueOpen}
        />
      )}

      <IssueDrawer
        issueRef={selectedIssueRef}
        projectId={states[0]?.project_id ?? ''} // the project the lists below belong to
        states={states}
        labels={labels}
        cycles={cycles}
        users={users}
        onClose={() => setSelectedIssueRef(null)}
        onSelectIssueRef={setSelectedIssueRef}
        currentUser={user}
        lastEvent={lastEvent}
      />

      <CommandPalette
        open={cmdOpen}
        onClose={() => setCmdOpen(false)}
        onSelectIssue={(iss) => setSelectedIssueRef(iss.identifier)}
        onNewIssue={() => {
          setNewIssueDefaultState('');
          setNewIssueOpen(true);
        }}
        onChangeView={changeView}
        onToggleTheme={() => setTheme((t) => (t === 'system' ? 'light' : t === 'light' ? 'dark' : 'system'))}
        onOpenSettings={() => setSettingsOpen(true)}
      />

      <SettingsModal
        open={settingsOpen}
        onClose={() => setSettingsOpen(false)}
        currentUser={user}
        currentProject={currentProject}
        labels={labels}
        onRefresh={() => void loadWorkspace(activeKey)}
      />
    </div>
  );
}
