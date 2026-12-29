import { preferences } from '../../utils/preferences';
import useAuthStore from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { canAccessAdminConsole, defaultAdminEntryPath } from '../../utils/roles';

export function usePortalConsole() {
  const { user, token } = useAuthStore();
  const configuredPath = useSettingsStore((state) => state.settings?.site?.admin_path);
  const adminPath = configuredPath || preferences.getItem('laiai_admin_path') || 'admin';
  const isAdmin = canAccessAdminConsole(user);
  return {
    isAdmin,
    isLoggedIn: Boolean(token && user),
    consolePath: isAdmin ? defaultAdminEntryPath(adminPath, user) : '/dashboard',
  };
}
