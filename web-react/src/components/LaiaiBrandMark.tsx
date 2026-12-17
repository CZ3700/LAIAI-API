import React, { useId } from 'react';

export interface LaiaiBrandMarkProps {
  size?: number;
  className?: string;
}

/**
 * LAIAI geometric beveled L-relay emblem (viewBox 0 0 256 256).
 * Responds to CSS variables --laiai-mark-a/b/c/d/glint for Light Liquid Glass and Titanium Dark.
 */
export const LaiaiBrandMark: React.FC<LaiaiBrandMarkProps> = ({ size = 28, className }) => {
  const uid = useId().replace(/:/g, '');
  const faceId = `laiai-face-${uid}`;
  const glintId = `laiai-glint-${uid}`;
  const clipId = `laiai-clip-${uid}`;

  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 256 256"
      className={className}
      style={{ width: size, height: size, flexShrink: 0, display: 'block' }}
      aria-hidden="true"
      focusable="false"
    >
      <defs>
        <linearGradient id={faceId} x1="0.158" y1="-0.092" x2="0.842" y2="1.092">
          <stop offset="0.04" stopColor="var(--laiai-mark-a, #D97757)" />
          <stop offset="0.30" stopColor="var(--laiai-mark-b, #C96442)" />
          <stop offset="0.48" stopColor="var(--laiai-mark-c, #B5502E)" />
          <stop offset="0.68" stopColor="var(--laiai-mark-d, #8F3D22)" />
          <stop offset="0.88" stopColor="var(--laiai-mark-b, #C96442)" />
        </linearGradient>
        <radialGradient
          id={glintId}
          cx="0.36"
          cy="0.32"
          r="0.58"
          gradientTransform="translate(0 -0.14) scale(1 1.32)"
        >
          <stop offset="0" stopColor="var(--laiai-mark-glint, #FAF9F5)" stopOpacity="0.62" />
          <stop offset="0.86" stopColor="var(--laiai-mark-glint, #FAF9F5)" stopOpacity="0" />
        </radialGradient>
        <clipPath id={clipId}>
          <path d="M24 0H44L78 34V198H216L256 238Q252 256 234 256H24Q0 256 0 232V24Q0 0 24 0Z" />
          <path d="M134 0H234Q256 0 256 24V126L212 82V42H176Z" />
        </clipPath>
      </defs>
      <g clipPath={`url(#${clipId})`}>
        <rect width="256" height="256" fill={`url(#${faceId})`} />
        <rect width="256" height="256" fill={`url(#${glintId})`} />
      </g>
    </svg>
  );
};

export default LaiaiBrandMark;
