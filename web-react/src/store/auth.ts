import { create } from 'zustand';
import type { User } from '../types';

export type { User } from '../types';

const AUTH_STORAGE_KEY = 'laiai_auth';
const SESSION_ONLY_KEY = 'laiai_session_only';
export const noticeSessionKey = (account: string) => 'laiai_console_notices:' + account;
type Snapshot = { user: User | null; token: string | null };
const empty: Snapshot = { user: null, token: null };

// Resolve each token with the user from the same store. A different tab may
// change the remembered organization while this tab still has a form open.
function readSnapshot(storage: Storage): Snapshot | null {
  const raw = storage.getItem(AUTH_STORAGE_KEY);
  if (raw !== null) {
    const snapshot = JSON.parse(raw);
    if (typeof snapshot?.token !== 'string' || !snapshot.token) return empty;
    return { token: snapshot.token, user: snapshot.user ?? null };
  }
  const token = storage.getItem('token');
  if (!token) return null;
  const user = storage.getItem('user');
  return { token, user: user ? JSON.parse(user) : null };
}

function tabMode() {
  try { return sessionStorage.getItem(SESSION_ONLY_KEY); } catch { return null; }
}

export function getAuthFromStorage(): Snapshot {
  try {
    const own = readSnapshot(sessionStorage);
    if (own) return own;
    if (tabMode()) return empty;
    return readSnapshot(localStorage) ?? empty;
  } catch {
    // An unavailable or corrupt tab cannot safely inherit another identity.
    return empty;
  }
}

function writeSnapshot(storage: Storage, snapshot: Snapshot, direct: boolean) {
  const { token, user } = snapshot;
  if (token) storage.setItem(AUTH_STORAGE_KEY, JSON.stringify(snapshot));
  else storage.removeItem(AUTH_STORAGE_KEY);
  if (direct && token) storage.setItem('token', token);
  else storage.removeItem('token');
  if (direct && user) storage.setItem('user', JSON.stringify(user));
  else storage.removeItem('user');
}

function saveTab(snapshot: Snapshot, sessionOnly: boolean) {
  try {
    if (!snapshot.token) sessionStorage.setItem(SESSION_ONLY_KEY, 'signed-out');
    else if (sessionOnly) sessionStorage.setItem(SESSION_ONLY_KEY, '1');
    else sessionStorage.removeItem(SESSION_ONLY_KEY);
    writeSnapshot(sessionStorage, snapshot, sessionOnly);
  } catch {
    // Private WebViews can run entirely in memory.
  }
}

function saveShared(snapshot: Snapshot, previous?: string | null) {
  try {
    if (previous !== undefined && readSnapshot(localStorage)?.token !== previous) return;
    writeSnapshot(localStorage, snapshot, true);
  } catch {
    // The current tab remains authoritative if persistence is unavailable.
  }
}

interface AuthState extends Snapshot {
  isLoggedIn: boolean;
  setUser: (user: User | null) => void;
  setAuth: (user: User | null, token: string | null, useSession?: boolean) => void;
  logout: () => void;
}

let sessionOnly = tabMode() === '1';
const initial = getAuthFromStorage();
if (initial.token) saveTab(initial, sessionOnly);

export const useAuthStore = create<AuthState>((set, get) => ({
  ...initial,
  isLoggedIn: Boolean(initial.token),
  setUser: (user) => {
    const { token, user: current } = get();
    if (!token) return;
    if (user && current) {
      if (String(current.id) !== String(user.id)) return;
      if (current.org_id != null && user.org_id != null && current.org_id !== user.org_id) return;
      if (current.org_id != null && user.org_id == null) user = { ...user, org_id: current.org_id };
    }
    saveTab({ user, token }, sessionOnly);
    if (!sessionOnly) saveShared({ user, token }, token);
    set({ user });
  },
  setAuth: (user, token, useSession = sessionOnly) => {
    if (!token) return get().logout();
    sessionOnly = useSession;
    saveTab({ user, token }, sessionOnly);
    if (!sessionOnly) saveShared({ user, token });
    set({ user, token, isLoggedIn: true });
  },
  logout: () => {
    const account = get().user?.id;
    if (account) {
      try { sessionStorage.removeItem(noticeSessionKey(String(account))); } catch { /* tab storage may be unavailable */ }
    }
    saveTab(empty, false);
    if (!sessionOnly) saveShared(empty, get().token);
    sessionOnly = false;
    set({ ...empty, isLoggedIn: false });
  },
}));

export function currentRequestToken() {
  return useAuthStore.getState().token;
}

export default useAuthStore;
