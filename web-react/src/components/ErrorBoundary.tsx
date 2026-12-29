import { chunkFailure, recoverRoute } from '../utils/recovery';
import i18n from '../i18n';
import { Component, type ReactNode, type ErrorInfo } from 'react';
import LaiaiBrandMark from './LaiaiBrandMark';
import './recovery.css';

interface Props {
  children?: ReactNode;
  page?: boolean;
}

interface State {
  hasError: boolean;
  error: Error | null;
}

export class ErrorBoundary extends Component<Props, State> {
  public state: State = {
    hasError: false,
    error: null,
  };

  public static getDerivedStateFromError(error: Error): State {
    return { hasError: true, error };
  }

  public componentDidCatch(error: Error, errorInfo: ErrorInfo) {
    console.error('ErrorBoundary caught an error:', error, errorInfo);
    if (this.props.page) recoverRoute(error);
  }

  private handleReload = () => window.location.reload();

  private handleReset = () => {
    this.setState({ hasError: false, error: null });
  };

  public render() {
    if (!this.state.hasError) return this.props.children;
    const needsReload = chunkFailure(this.state.error);
    const refresh = <button type="button" onClick={this.handleReload}>{i18n.t('common.refresh')}</button>;
    const retry = <button type="button" onClick={this.handleReset}>{i18n.t('common.try_again')}</button>;

    // Keep a chart failure local so retrying won't discard the surrounding form.
    if (!this.props.page) {
      return (
        <div className="recovery-panel">
          <span role="alert">{i18n.t('common.panel_error')}</span>
          {needsReload ? refresh : retry}
        </div>
      );
    }

    return (
      <main className="recovery-page">
        <section>
          <a href="/home"><LaiaiBrandMark size={23} />{i18n.t('menu.portal_home')}</a>
          <div role="alert">
            <h1>{i18n.t('common.page_error')}</h1>
            <p>{i18n.t(needsReload ? 'common.reload_page_hint' : 'common.page_retry_hint')}</p>
          </div>
          <div className="recovery-actions">
            {!needsReload && retry}
            {refresh}
          </div>
        </section>
      </main>
    );
  }
}

export default ErrorBoundary;
