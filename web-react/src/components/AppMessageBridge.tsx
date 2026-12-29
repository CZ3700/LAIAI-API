import React, { useContext, useMemo } from 'react';
import AppContext from 'antd/es/app/context';
import { toastMessage } from '../utils/toastMessage';

export function AppMessageBridge({ children }: { children: React.ReactNode }) {
  const app = useContext(AppContext);
  const value = useMemo(() => ({ ...app, message: toastMessage }), [app]);
  return <AppContext.Provider value={value}>{children}</AppContext.Provider>;
}
