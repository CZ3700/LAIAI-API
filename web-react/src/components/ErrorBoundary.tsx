import { chunkFailure, recoverRoute } from '../utils/recovery';
import i18n from '../i18n';
import React, { Component, type ReactNode, type ErrorInfo } from 'react';
import { Result, Button } from 'antd';
import { ReloadOutlined } from '@ant-design/icons';

interface Props {
  children?: ReactNode;
  fallbackTitle?: string;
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
    recoverRoute(error);
  }

  private handleReload = () => window.location.reload();

  private handleReset = () => {
    this.setState({ hasError: false, error: null });
  };

  public render() {
    if (this.state.hasError) {
      return (
        <div style={{ padding: '32px 16px', display: 'flex', justifyContent: 'center' }}>
          <Result
            status="error"
            title={this.props.fallbackTitle || i18n.t('common.page_error')}
            subTitle={i18n.t('common.page_retry_hint')}
            extra={[
              <Button
                type="primary"
                key="reload"
                icon={<ReloadOutlined />}
                onClick={this.handleReload}
              >
                {i18n.t('common.refresh')}
              </Button>,
              !chunkFailure(this.state.error) && <Button key="retry" onClick={this.handleReset}>
                {i18n.t('common.try_again')}
              </Button>,
            ]}
          />
        </div>
      );
    }

    return this.props.children;
  }
}

export default ErrorBoundary;
