export interface User {
  id: string;
  email: string;
  name: string;
  role: 'admin' | 'member';
  disabled_at?: string;
  created_at: string;
}

// ImportedProject is the answer to a JSON import: the new project, and the
// issues left unassigned because no enabled user has their email.
export interface ImportedProject extends Project {
  unassigned?: string[];
}

// unassignedNotice is the message shown after an import that left issues
// unassigned, or null when it left none.
export function unassignedNotice(unassigned?: string[]): string | null {
  if (!unassigned?.length) return null;
  return `Imported. No enabled user has the assignee's email, so these issues are unassigned:\n${unassigned.join('\n')}`;
}

export interface Project {
  id: string;
  key: string;
  name: string;
  description: string;
  issue_seq: number;
  issue_count: number;
  open_issue_count: number;
  created_at: string;
}

export interface WorkflowState {
  id: string;
  project_id: string;
  name: string;
  category: 'backlog' | 'unstarted' | 'started' | 'completed' | 'canceled';
  color: string;
  position: number;
}

export interface Cycle {
  id: string;
  project_id: string;
  name: string;
  description: string;
  start_date: string;
  end_date: string;
  status: 'upcoming' | 'active' | 'completed';
  issue_count: number;
  completed_count: number;
  created_at: string;
}

export interface Label {
  id: string;
  project_id: string;
  name: string;
  color: string;
}

export interface IssueSummary {
  id: string;
  identifier: string;
  title: string;
  state_id: string;
  state_name: string;
  state_category: string;
  state_color: string;
  priority: number;
  assignee_id?: string;
  assignee_name?: string;
}

export interface Issue {
  id: string;
  project_id: string;
  project_key: string;
  number: number;
  identifier: string;
  parent_id?: string;
  parent_identifier?: string;
  title: string;
  description: string;
  state_id: string;
  state_name: string;
  state_category: WorkflowState['category'];
  state_color: string;
  priority: number;
  assignee_id?: string;
  assignee_name?: string;
  creator_id: string;
  creator_name: string;
  cycle_id?: string;
  cycle_name?: string;
  start_date?: string; // YYYY-MM-DD, no later than due_date
  due_date?: string; // YYYY-MM-DD
  position: number;
  labels: Label[];
  sub_issue_count: number;
  sub_issue_done_count: number;
  sub_issues?: IssueSummary[];
  comment_count: number;
  blocked_by_count: number; // unfinished issues blocking this one
  links?: IssueLink[]; // only on single-issue reads
  created_at: string;
  updated_at: string;
}

// A named issue query of the signed-in user (#17).
export interface SavedFilter {
  id: string;
  name: string;
  query: string;
  position: number;
  created_at: string;
}

// queryFilterParams builds the /api/issues parameters that find the issues of
// projectKey matching query (the issue query syntax), or null when the query
// is blank and nothing should be filtered.
// A query that names its own project (project:KEY) is sent without the
// project parameter, which the server would otherwise reject as set twice;
// the board then shows only the matches that are in its project.
export function queryFilterParams(projectKey: string, query: string): Record<string, string> | null {
  const q = query.trim();
  if (!q) return null;
  if (/(^|\s)project:/i.test(q)) return { q };
  return { project: projectKey, q };
}

export type LinkKind = 'blocks' | 'blocked_by' | 'relates' | 'duplicates' | 'duplicated_by';

export interface IssueLink {
  kind: LinkKind;
  issue: IssueSummary;
}

export interface Comment {
  id: string;
  issue_id: string;
  author_id: string;
  author_name: string;
  body: string;
  via?: string; // API token name when posted through one (e.g. an agent)
  created_at: string;
  updated_at: string;
}

export interface Activity {
  id: string;
  issue_id: string;
  actor_id: string;
  actor_name: string;
  action: string;
  field?: string;
  old_value?: string;
  new_value?: string;
  via?: string;
  created_at: string;
}

// #7: someone else commented on, changed the state of, or changed the
// assignee of an issue you watch or are assigned to.
export interface Notification {
  id: string;
  user_id: string;
  issue_id: string;
  identifier: string;
  title: string;
  project_id: string;
  project_key: string;
  actor_id: string;
  actor_name: string;
  kind: 'comment' | 'state' | 'assigned' | string;
  created_at: string;
  read_at?: string;
}

export interface APIToken {
  id: string;
  user_id: string;
  name: string;
  token_prefix: string;
  access: 'read' | 'write';
  project_keys: string[]; // empty: every project
  created_at: string;
  last_used_at?: string;
}

export interface Invite {
  id: string;
  code: string;
  role: 'admin' | 'member';
  created_by: string;
  used_by?: string;
  expires_at: string;
  created_at: string;
}

// An outgoing webhook (#8). secret is only in the reply that creates it.
export interface Webhook {
  id: string;
  url: string;
  project_id: string; // empty: every project
  project_key: string;
  enabled: boolean;
  last_status: number; // 0: no answer (or never sent)
  last_error: string;
  last_delivery_at: string | null;
  created_at: string;
  secret?: string;
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {};
  if (init?.body && !(init.body instanceof FormData)) {
    headers['Content-Type'] = 'application/json';
  }
  const res = await fetch(path, {
    ...init,
    headers: { ...headers, ...(init?.headers as Record<string, string> | undefined) },
    credentials: 'same-origin',
  });
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const errBody = await res.json();
      if (errBody?.error) msg = errBody.error;
    } catch {
      // ignore json parse error
    }
    throw new Error(msg);
  }
  return res.json();
}

export const api = {
  authStatus: () => req<{ has_users: boolean; user: User | null }>('/api/auth/status'),
  setup: (email: string, name: string, password: string) =>
    req<{ user: User }>('/api/auth/setup', {
      method: 'POST',
      body: JSON.stringify({ email, name, password }),
    }),
  login: (email: string, password: string) =>
    req<{ user: User }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ email, password }),
    }),
  logout: () => req<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  acceptInvite: (code: string, email: string, name: string, password: string) =>
    req<{ user: User }>('/api/auth/accept-invite', {
      method: 'POST',
      body: JSON.stringify({ code, email, name, password }),
    }),

  listUsers: () => req<User[]>('/api/users'),
  createUser: (email: string, name: string, password: string, role: string) =>
    req<User>('/api/users', {
      method: 'POST',
      body: JSON.stringify({ email, name, password, role }),
    }),

  updateUser: (id: string, patch: { role?: 'admin' | 'member'; disabled?: boolean }) =>
    req<User>(`/api/users/${id}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  deleteUser: (id: string) => req<{ ok: boolean }>(`/api/users/${id}`, { method: 'DELETE' }),
  resetPassword: (id: string, password: string) =>
    req<{ ok: boolean }>(`/api/users/${id}/password`, { method: 'POST', body: JSON.stringify({ password }) }),
  changePassword: (current_password: string, new_password: string) =>
    req<{ ok: boolean }>('/api/auth/password', {
      method: 'POST',
      body: JSON.stringify({ current_password, new_password }),
    }),

  listTokens: () => req<APIToken[]>('/api/tokens'),
  createToken: (name: string, access: 'read' | 'write', projects: string[]) =>
    req<{ token: string; token_meta: APIToken }>('/api/tokens', {
      method: 'POST',
      body: JSON.stringify({ name, access, projects }),
    }),
  deleteToken: (id: string) => req<{ ok: boolean }>(`/api/tokens/${id}`, { method: 'DELETE' }),

  listInvites: () => req<Invite[]>('/api/invites'),
  createInvite: (role: string) =>
    req<Invite>('/api/invites', {
      method: 'POST',
      body: JSON.stringify({ role }),
    }),

  deleteInvite: (id: string) => req<{ ok: boolean }>(`/api/invites/${id}`, { method: 'DELETE' }),

  listWebhooks: () => req<Webhook[]>('/api/webhooks'),
  createWebhook: (url: string, project: string) =>
    req<Webhook>('/api/webhooks', { method: 'POST', body: JSON.stringify({ url, project }) }),
  updateWebhook: (id: string, patch: { url?: string; project?: string; enabled?: boolean }) =>
    req<Webhook>(`/api/webhooks/${id}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  deleteWebhook: (id: string) => req<{ ok: boolean }>(`/api/webhooks/${id}`, { method: 'DELETE' }),
  testWebhook: (id: string) => req<{ status: number; error: string }>(`/api/webhooks/${id}/test`, { method: 'POST' }),

  listProjects: () => req<Project[]>('/api/projects'),
  createProject: (key: string, name: string, description: string) =>
    req<Project>('/api/projects', {
      method: 'POST',
      body: JSON.stringify({ key, name, description }),
    }),
  getProjectBundle: (ref: string) =>
    req<{ project: Project; states: WorkflowState[]; labels: Label[]; cycles: Cycle[] }>(
      `/api/projects/${encodeURIComponent(ref)}`
    ),

  updateProject: (ref: string, name: string, description: string) =>
    req<Project>(`/api/projects/${encodeURIComponent(ref)}`, {
      method: 'PATCH',
      body: JSON.stringify({ name, description }),
    }),
  deleteProject: (ref: string) =>
    req<{ ok: boolean }>(`/api/projects/${encodeURIComponent(ref)}`, { method: 'DELETE' }),
  deleteCycle: (id: string) => req<{ ok: boolean }>(`/api/cycles/${id}`, { method: 'DELETE' }),

  createLabel: (projectRef: string, name: string, color: string) =>
    req<Label>(`/api/projects/${encodeURIComponent(projectRef)}/labels`, {
      method: 'POST',
      body: JSON.stringify({ name, color }),
    }),
  deleteLabel: (id: string) => req<{ ok: boolean }>(`/api/labels/${id}`, { method: 'DELETE' }),

  createCycle: (
    projectRef: string,
    payload: { name: string; description: string; start_date: string; end_date: string; status: string }
  ) =>
    req<Cycle>(`/api/projects/${encodeURIComponent(projectRef)}/cycles`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateCycle: (
    id: string,
    // Only the fields sent change.
    payload: Partial<{ name: string; description: string; start_date: string; end_date: string; status: string }>
  ) =>
    req<Cycle>(`/api/cycles/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  listIssues: (params: Record<string, string>) => {
    const qs = new URLSearchParams();
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== '') qs.set(k, v);
    });
    return req<Issue[]>(`/api/issues?${qs.toString()}`);
  },
  getIssue: (ref: string) => req<Issue>(`/api/issues/${encodeURIComponent(ref)}`),

  listFilters: () => req<SavedFilter[]>('/api/filters'),
  createFilter: (name: string, query: string) =>
    req<SavedFilter>('/api/filters', { method: 'POST', body: JSON.stringify({ name, query }) }),
  updateFilter: (id: string, patch: Partial<Pick<SavedFilter, 'name' | 'query' | 'position'>>) =>
    req<SavedFilter>(`/api/filters/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  deleteFilter: (id: string) => req<{ ok: boolean }>(`/api/filters/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  getIssueDetail: (ref: string) =>
    req<{ issue: Issue; comments: Comment[]; activities: Activity[]; watching?: boolean }>(
      `/api/issues/${encodeURIComponent(ref)}?detail=1`
    ),
  setWatching: (ref: string, on: boolean) =>
    req<{ watching: boolean }>(`/api/issues/${encodeURIComponent(ref)}/watch`, { method: on ? 'PUT' : 'DELETE' }),
  listNotifications: () => req<{ notifications: Notification[]; unread_count: number }>('/api/notifications'),
  markNotificationsRead: (which: { ids: string[] } | { all: true }) =>
    req<{ unread_count: number }>('/api/notifications/read', { method: 'POST', body: JSON.stringify(which) }),
  createIssue: (payload: {
    project_ref: string;
    parent_ref?: string;
    title: string;
    description?: string;
    state_id?: string;
    priority?: number;
    assignee_id?: string;
    cycle_id?: string;
    due_date?: string;
    label_ids?: string[];
  }) =>
    req<Issue>('/api/issues', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateIssue: (ref: string, patch: Record<string, unknown>) =>
    req<Issue>(`/api/issues/${encodeURIComponent(ref)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  checkItem: (ref: string, target: { index: number; expect: string; checked: boolean }) =>
    req<Issue>(`/api/issues/${encodeURIComponent(ref)}/checklist`, {
      method: 'POST',
      body: JSON.stringify(target),
    }),
  linkIssues: (ref: string, kind: LinkKind, target: string) =>
    req<Issue>(`/api/issues/${encodeURIComponent(ref)}/links`, {
      method: 'POST',
      body: JSON.stringify({ kind, target }),
    }),
  unlinkIssues: (ref: string, target: string) =>
    req<Issue>(`/api/issues/${encodeURIComponent(ref)}/links/${encodeURIComponent(target)}`, { method: 'DELETE' }),
  deleteIssue: (ref: string) =>
    req<{ ok: boolean }>(`/api/issues/${encodeURIComponent(ref)}`, {
      method: 'DELETE',
    }),
  updateComment: (id: string, body: string) =>
    req<Comment>(`/api/comments/${id}`, { method: 'PATCH', body: JSON.stringify({ body }) }),
  deleteComment: (id: string) => req<{ ok: boolean }>(`/api/comments/${id}`, { method: 'DELETE' }),
  addComment: (ref: string, body: string) =>
    req<Comment>(`/api/issues/${encodeURIComponent(ref)}/comments`, {
      method: 'POST',
      body: JSON.stringify({ body }),
    }),
  searchIssues: (q: string) => req<Issue[]>(`/api/search?q=${encodeURIComponent(q)}`),

  uploadAttachment: async (file: File, issueId?: string) => {
    const fd = new FormData();
    fd.append('file', file);
    if (issueId) fd.append('issue_id', issueId);
    return req<{ markdown: string }>('/api/attachments', {
      method: 'POST',
      body: fd,
    });
  },
  importProject: (bundle: unknown) =>
    req<ImportedProject>('/api/projects/import', {
      method: 'POST',
      body: JSON.stringify(bundle),
    }),
};

// assignableUsers lists enabled users for pickers, keeping the currently selected
// user (even if disabled) so an existing assignment still shows its name.
export function assignableUsers(users: User[], selectedId?: string): User[] {
  return users.filter((u) => !u.disabled_at || u.id === selectedId);
}

// describeActivity turns an activity into the text after the actor's name.
export function describeActivity(ac: Pick<Activity, 'action' | 'field' | 'old_value' | 'new_value'>): string {
  if (ac.action === 'created') return 'created this issue';
  if (ac.field === 'checklist') return ac.new_value ?? '';
  if (ac.field === 'description') return 'edited the description';
  if (ac.field === 'link') {
    if (ac.new_value) return `linked: ${ac.new_value.replace('_', ' ')}`;
    // Older entries hold only the other issue; newer ones "kind KEY-N".
    const old = ac.old_value ?? '';
    return old.includes(' ') ? `unlinked: ${old.replace('_', ' ')}` : `removed the link to ${old}`;
  }
  const field = ac.field === 'due_date' ? 'due date' : ac.field === 'start_date' ? 'start date' : ac.field;
  return `changed ${field} from "${ac.old_value || 'none'}" to "${ac.new_value || 'none'}"`;
}

// tokenScopeLabel describes what an API token may do, e.g. "read · DEV, OPS".
export function tokenScopeLabel(t: Pick<APIToken, 'access' | 'project_keys'>): string {
  const projects = t.project_keys.length ? t.project_keys.join(', ') : 'all projects';
  return `${t.access} · ${projects}`;
}

export const PRIORITIES = [
  // Grayscale only: the label carries the meaning, not a color.
  { value: 0, label: 'No priority', short: '—', color: 'text-dim' },
  { value: 1, label: 'Low', short: 'Low', color: 'text-muted' },
  { value: 2, label: 'Medium', short: 'Medium', color: 'text-muted' },
  { value: 3, label: 'High', short: 'High', color: 'text-fg' },
  { value: 4, label: 'Urgent', short: 'Urgent', color: 'text-fg' },
] as const;

export function getPriorityMeta(p: number) {
  return PRIORITIES.find((x) => x.value === p) ?? PRIORITIES[0];
}
