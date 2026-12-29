import { useState } from 'react';
import { Grid, Select, Tabs, type TabsProps } from 'antd';
import './adminForms.css';

// On small screens use one full-width selector. Keep the same tab panes
// mounted across viewport and language changes so drafts retain their state.
export default function AdminSectionTabs({ label, items = [], activeKey, onChange, ...props }:
  Pick<TabsProps, 'activeKey' | 'items' | 'onChange' | 'destroyOnHidden'> & { label: string }) {
  const isMobile = Boolean(Grid.useBreakpoint().xs);
  const [selected, setSelected] = useState(items[0]?.key);
  const current = activeKey ?? selected;
  const select = (key: string) => {
    setSelected(key);
    onChange?.(key);
  };
  return (
    <>
      {isMobile && (
        <Select aria-label={label} className="admin-section-select" value={current} onChange={select}
          options={items.map(({ key, label, disabled }) => ({ value: key, label, disabled }))}
          classNames={{ popup: { root: 'admin-section-options' } }} />
      )}
      <Tabs {...props} activeKey={current} onChange={select} items={items}
        tabBarStyle={isMobile ? { display: 'none' } : undefined} />
    </>
  );
}
