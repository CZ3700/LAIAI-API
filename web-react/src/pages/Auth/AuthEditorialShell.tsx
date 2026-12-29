import type { ReactNode } from 'react';
import { Button, ConfigProvider } from 'antd';
import { ArrowRight } from 'lucide-react';
import PortalLayout from '../Portal/PortalLayout';
import ProtocolMap from './ProtocolMap';
import './authEditorial.css';

interface AuthEditorialShellProps {
  admin?: boolean;
  title: string;
  subtitle: ReactNode;
  bottomSlot?: ReactNode;
  children: ReactNode;
}

function AuthHeading({ title }: { title: string }) {
  // Keep vowels, tone marks and their base letters together in Thai and Vietnamese.
  const splitCharacters = /[\u3040-\u30ff\u3400-\u9fff]/u.test(title);
  const parts = splitCharacters ? Array.from(title) : title.split(/(\s+)/);
  return (
    <h1 className="auth-heading" key={title} aria-label={title} data-words={!splitCharacters}>
      {parts.map((part, index) => part.trim() ? (
        <span key={index} aria-hidden="true" style={{ animationDelay: `${index * 28}ms` }}>{part}</span>
      ) : part)}
    </h1>
  );
}

export function AuthSubmit({ loading, children }: { loading: boolean; children: ReactNode }) {
  return (
    <Button
      className="auth-submit"
      type="primary"
      htmlType="submit"
      loading={loading}
      icon={<ArrowRight size={17} aria-hidden />}
      iconPlacement="end"
      block
    >
      {children}
    </Button>
  );
}

export function AuthEditorialShell({ admin, title, subtitle, bottomSlot, children }: AuthEditorialShellProps) {
  return (
    <PortalLayout activeKey="auth" title={title}>
      <div className="auth-main" data-admin={admin}>
        <ProtocolMap side="left" />
        <div className="auth-form-wrap">
          <AuthHeading title={title} />
          <p className="auth-subtitle">{subtitle}</p>

          <ConfigProvider
            form={{ requiredMark: false }}
            theme={{ token: { borderRadius: 5, borderRadiusLG: 5, controlHeightLG: 48 } }}
          >
            {children}
          </ConfigProvider>

          {bottomSlot && <div className="auth-return">{bottomSlot}</div>}
        </div>
        <ProtocolMap side="right" />
      </div>
    </PortalLayout>
  );
}

export default AuthEditorialShell;
