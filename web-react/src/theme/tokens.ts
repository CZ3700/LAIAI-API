/** Shared by Ant Design and the custom surfaces in index.css. */
export type ThemeMode = 'light' | 'dark';

const light = {
  canvas: '#f8f7f2', panel: '#fffefa', raised: '#fffefa', ink: '#20221d',
  muted: '#6d7164', line: '#e4e2d8', border: '#cecec2', hover: '#f4f3ed',
  accent: '#a34c30', tint: '#f6e9df', tintHover: '#f3e2d6', focus: '#97452c',
  primaryHover: '#383b32', primaryActive: '#12130f', menu: '#505348', info: '#476b80',
  success: '#397452', warning: '#8a5d1d', error: '#ac3c31',
  infoBg: '#edf2f4', successBg: '#eef5ef', warningBg: '#faf2e4', errorBg: '#fbeeea',
  infoLine: '#c7d7df', successLine: '#c2d9ca', warningLine: '#e5d2ae', errorLine: '#ebc6be',
};
const dark = {
  canvas: '#181916', panel: '#22231f', raised: '#2b2d27', ink: '#f3f1e8',
  muted: '#b0b2a6', line: '#383a32', border: '#4c4e44', hover: '#2e3029',
  accent: '#eba785', tint: '#3b2b23', tintHover: '#50372a', focus: '#f5b695',
  primaryHover: '#e2e1d6', primaryActive: '#fffefa', menu: '#d0d1c6', info: '#94bed4',
  success: '#89cbaa', warning: '#edc38e', error: '#ff9386',
  infoBg: '#232e33', successBg: '#222f28', warningBg: '#332d22', errorBg: '#392724',
  infoLine: '#3d535e', successLine: '#375747', warningLine: '#614c31', errorLine: '#704139',
};

const palette = (mode: ThemeMode) => mode === 'light' ? light : dark;

export function getAntdThemeTokens(mode: ThemeMode) {
  const p = palette(mode);
  return {
    colorPrimary: p.ink,
    colorPrimaryHover: p.primaryHover,
    colorPrimaryActive: p.primaryActive,
    colorPrimaryBg: p.tint,
    colorPrimaryBgHover: p.tintHover,
    colorPrimaryBorder: p.focus + '55',
    colorPrimaryBorderHover: p.focus,
    colorLink: p.accent,
    colorLinkHover: p.focus,
    colorLinkActive: p.ink,
    colorInfo: p.info,
    colorSuccess: p.success,
    colorWarning: p.warning,
    colorError: p.error,
    colorInfoBg: p.infoBg,
    colorSuccessBg: p.successBg,
    colorWarningBg: p.warningBg,
    colorErrorBg: p.errorBg,
    colorInfoBorder: p.infoLine,
    colorSuccessBorder: p.successLine,
    colorWarningBorder: p.warningLine,
    colorErrorBorder: p.errorLine,
    colorSuccessText: p.success,
    colorWarningText: p.warning,
    colorErrorText: p.error,
    colorInfoText: p.info,
    colorTextLightSolid: '#fff',
    borderRadius: 7,
    borderRadiusLG: 10,
    colorBgLayout: p.canvas,
    colorBgContainer: p.panel,
    colorBgElevated: p.raised,
    colorTextBase: p.ink,
    colorText: p.ink,
    colorTextSecondary: p.muted,
    colorTextDescription: p.muted,
    colorTextPlaceholder: p.muted,
    colorBorder: p.border,
    colorBorderSecondary: p.line,
    controlOutline: p.focus + '2e',
    controlItemBgActive: p.tint,
    controlItemBgActiveHover: p.tintHover,
    controlItemBgHover: p.hover,
    fontFamily: 'var(--sans)',
  };
}

export function getSiderMenuTokens(mode: ThemeMode) {
  const p = palette(mode);
  return {
    itemHeight: 38,
    itemMarginInline: 8,
    itemMarginBlock: 2,
    itemHoverBg: p.hover,
    itemSelectedBg: p.tint,
    itemActiveBg: p.tintHover,
    itemSelectedColor: p.accent,
    itemHoverColor: p.ink,
    itemColor: p.menu,
    darkItemBg: dark.panel,
    darkPopupBg: dark.raised,
    darkSubMenuItemBg: dark.panel,
    darkItemSelectedBg: dark.tint,
    darkItemSelectedColor: dark.accent,
    darkItemHoverBg: dark.hover,
    darkItemHoverColor: dark.ink,
    darkItemColor: dark.menu,
    darkGroupTitleColor: dark.muted,
  };
}

export function getAntdComponentTokens(mode: ThemeMode) {
  const p = palette(mode);
  return {
    Layout: { siderBg: p.panel, headerBg: p.panel, bodyBg: p.canvas },
    Menu: { ...getSiderMenuTokens(mode), itemHeight: 42, iconSize: 17 },
    Button: { primaryShadow: 'none', defaultShadow: 'none', primaryColor: p.panel, fontWeight: 500 },
    Tooltip: { colorTextLightSolid: '#fff' },
    Radio: {
      buttonSolidCheckedBg: p.ink,
      buttonSolidCheckedColor: p.panel,
      buttonSolidCheckedHoverBg: p.primaryHover,
    },
    Card: { colorBorderSecondary: p.line, headerFontSize: 16 },
    Modal: { contentBg: p.raised, headerBg: p.raised, footerBg: 'transparent' },
    Select: { optionSelectedBg: p.tint, optionSelectedColor: p.ink, optionActiveBg: p.hover },
    Table: {
      headerBg: p.canvas, headerColor: p.muted, borderColor: p.line,
      rowHoverBg: p.canvas, rowSelectedBg: p.tint, rowSelectedHoverBg: p.tintHover,
      headerSplitColor: 'transparent',
    },
    Tabs: { inkBarColor: p.accent, itemSelectedColor: p.ink, itemHoverColor: p.accent },
  };
}

export function softAccent(mode: ThemeMode) {
  const p = palette(mode);
  return { background: p.tint, color: p.accent, border: '1px solid ' + p.focus + '44' };
}

export function solidAccent(mode: ThemeMode) {
  const p = palette(mode);
  return { background: p.ink, color: p.panel };
}
