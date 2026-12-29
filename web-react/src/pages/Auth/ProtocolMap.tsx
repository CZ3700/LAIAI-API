import { useTranslation } from 'react-i18next';
import { Braces, KeyRound, Link2, MessagesSquare, MessageSquareText, SquareTerminal } from 'lucide-react';

type Side = 'left' | 'right';

const branches = [
  {
    left: { name: 'common.model', Icon: Link2 },
    right: { name: '/v1/messages', Icon: MessageSquareText },
    x: 252, y: 50, port: 176,
  },
  {
    left: { name: 'common.api_key_label', Icon: KeyRound },
    right: { name: '/v1/responses', Icon: Braces },
    x: 296, y: 200, port: 200,
  },
  {
    left: { name: 'SDK', Icon: SquareTerminal },
    right: { name: '/v1/chat/completions', Icon: MessagesSquare },
    x: 252, y: 350, port: 224,
  },
];

// Use a common coordinate system for the scalable wires and the fixed-size protocol icons.
function strand({ x, y, port }: typeof branches[number], spread = 0) {
  const dx = x * 0.48;
  return `M0 ${port + spread * .32} C${dx} ${port + spread} ${x - dx} ${y - spread} ${x} ${y}`;
}

export default function ProtocolMap({ side }: { side: Side }) {
  const { t } = useTranslation();
  return (
    <div className="auth-map" data-side={side} aria-hidden="true">
      {branches.map((branch, index) => {
        const { name, Icon } = branch[side];
        const { x, y } = branch;
        const path = strand(branch);
        // Each outbound signal follows its matching inbound signal at the form.
        const delay = (index - branches.length) * 1600;
        const timing = { animationDelay: `${delay}ms` };
        return (
          <div className="auth-route" key={name}>
            <svg viewBox="0 0 400 400" preserveAspectRatio="none" fill="none" focusable="false">
              <g stroke="currentColor">
                {[-32, -23, -15, -8, 8, 15, 23, 32].map(spread => (
                  <path
                    key={spread}
                    d={strand(branch, spread)}
                    opacity={.29 - Math.abs(spread) * .006}
                    strokeWidth=".7"
                    vectorEffect="non-scaling-stroke"
                  />
                ))}
                <path d={path} opacity=".55" strokeWidth=".85" vectorEffect="non-scaling-stroke" />
              </g>
              <path
                className="auth-signal"
                d={path}
                style={timing}
                pathLength="100"
                stroke="currentColor"
                strokeWidth="2.6"
                strokeDasharray="1 1.8 1.5 1.8 3 111.9"
              />
            </svg>
            <div className="auth-node" style={{ left: `${side === 'left' ? 100 - x / 4 : x / 4}%`, top: `${y / 4}%` }}>
              <i className="auth-port" style={timing} />
              <Icon size={26} strokeWidth={1.5} />
              <span>{name.startsWith('common.') ? t(name) : name}</span>
            </div>
          </div>
        );
      })}
    </div>
  );
}
