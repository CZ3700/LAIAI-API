import type { ReactNode } from 'react';
import { ArrowRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import PortalLayout from './PortalLayout';
import './portalInfo.css';

interface InfoProps {
  page: 'about' | 'partners' | 'contact';
  title: string;
  intro: string;
  aside: ReactNode;
  children: ReactNode;
  route: number;
  brand?: string;
}

// An edge-on view of the home orbit. The chosen topic determines the lit path.
function OrbitPrint({ route }: { route: number }) {
  return (
    <svg className="info-orbit" viewBox="0 0 480 148" aria-hidden="true" fill="none">
      {Array.from({ length: 25 }, (_, i) => {
        const angle = (i - 12) * 1.08;
        const active = i === [2, 12, 22, 17][route];
        const height = 26 + 15 * Math.cos(angle / 9);
        return (
          <g key={i} transform={'rotate(' + angle + ' 240 74)'}>
            <ellipse cx="240" cy="74" rx="221" ry={height} opacity={i % 5 ? .21 : .38}
              stroke="currentColor" strokeWidth=".65" strokeDasharray={i % 3 === 1 ? '1 3' : undefined}/>
            {active && (
              <>
                <ellipse cx="240" cy="74" rx="221" ry={height} stroke="var(--ui-accent)" opacity=".65" />
                <ellipse className="info-transit" cx="240" cy="74" rx="221" ry={height}
                  pathLength="100" stroke="var(--ui-accent)" strokeWidth="2.2" strokeLinecap="round"
                  strokeDasharray=".1 .65 .35 .55 3.1 96" />
                <circle cx="461" cy="74" r="4.5" fill="var(--ui-accent)" stroke="var(--ui-canvas)" strokeWidth="2" />
                <circle cx="19" cy="74" r="3.5" fill="currentColor" stroke="var(--ui-canvas)" strokeWidth="2" />
              </>
            )}
          </g>
        );
      })}
    </svg>
  );
}

export function PortalInfoPage({ page, title, intro, aside, children, route, brand }: InfoProps) {
  const start = brand ? title.indexOf(brand) : -1;
  return (
    <PortalLayout activeKey={page}>
      <div className="ed-wrap info-page info-spread">
        <header className="info-intro">
          <h1>{brand && start >= 0
            ? <>{title.slice(0, start)}<em>{brand}</em>{title.slice(start + brand.length)}</>
            : title}</h1>
          <p>{intro}</p>
          {aside}
          <OrbitPrint route={route} />
        </header>
        <section className="info-detail">{children}</section>
      </div>
    </PortalLayout>
  );
}

export function InfoLink({ to, children }: { to: string; children: ReactNode }) {
  return <Link className="info-link" to={to}>{children}<ArrowRight size={17} aria-hidden /></Link>;
}
