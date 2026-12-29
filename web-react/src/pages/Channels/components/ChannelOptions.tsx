import type { CSSProperties } from 'react';
import { Grid, Segmented, Select } from 'antd';

type ChannelOptionsProps<T extends string> = {
  label: string;
  options: { label: string; value: T }[];
  value: T;
  onChange: (value: T) => void;
  size?: 'small';
  block?: boolean;
  style?: CSSProperties;
};

// Long option sets need a single focusable control on narrow screens. The
// selected value belongs to the page, so resizing keeps the current choice.
export function ChannelOptions<T extends string>({ label, block, style, ...props }: ChannelOptionsProps<T>) {
  const screens = Grid.useBreakpoint();
  if (screens.xs) {
    return (
      <Select<T>
        {...props}
        aria-label={label}
        style={{ ...style, width: block ? '100%' : 200, maxWidth: '100%' }}
      />
    );
  }
  return <Segmented<T> {...props} block={block} style={style} aria-label={label} />;
}
