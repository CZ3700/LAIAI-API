import React from 'react';
import ReactDOM from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import App from './App.tsx';
import './utils/timezoneInterceptor';
import './utils/patchAntdMessage';
import './i18n';
import './index.css';
import { AppThemeProvider } from './components/AppThemeProvider';
import ErrorBoundary from './components/ErrorBoundary';

import { recoverRoute } from './utils/recovery';

window.addEventListener('vite:preloadError', (event) => {
  recoverRoute(event.payload);
});
window.addEventListener('error', event => recoverRoute(event.error ?? event.message));

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ErrorBoundary page>
      <AppThemeProvider>
        <BrowserRouter>
          <App />
        </BrowserRouter>
      </AppThemeProvider>
    </ErrorBoundary>
  </React.StrictMode>,
);
