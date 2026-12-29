import { useState } from 'react';
import { Link } from 'react-router-dom';
import useSettingsStore from '../../store/settings';
import { InfoLink, PortalInfoPage } from './PortalInfoPage';
import { usePortalInfo } from './portalInfoCopy';

const tracks = ['partner', 'enterprise', 'supply'] as const;

export default function PortalPartners() {
  const { copy } = usePortalInfo();
  const [track, setTrack] = useState(0);
  const name = useSettingsStore(state => state.settings?.site?.name || 'LAIAI');
  return (
    <PortalInfoPage
      page="partners" route={track} brand={name}
      title={copy.partners(name)}
      intro={copy.partnersIntro}
      aside={
        <div className="info-actions">
          <InfoLink to="/home/contact?topic=partner">{copy.inquire}</InfoLink>
          <Link to="/docs">{copy.docs}</Link>
        </div>
      }
    >
      <h2>{copy.tracks}</h2>
      <p>{copy.choose}</p>
      <div className="info-tracks">
        {tracks.map((topic, index) => {
          const [title, detail] = copy.tracksCopy[topic];
          return (
            <Link to={'/home/contact?topic=' + topic} key={topic}
              onPointerEnter={() => setTrack(index)} onFocus={() => setTrack(index)}>
              <span aria-hidden>0{index + 1}</span>
              <div><h3>{title}</h3><p>{detail}</p></div>
            </Link>
          );
        })}
      </div>
      <InfoLink to="/home/models">{copy.models}</InfoLink>
    </PortalInfoPage>
  );
}
