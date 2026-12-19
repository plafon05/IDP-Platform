import type { ThemeConfig } from 'antd';

export const theme: ThemeConfig = {
  token: {
    colorPrimary: '#235ad8',
    colorInfo: '#235ad8',
    colorSuccess: '#08785d',
    colorWarning: '#a56208',
    colorError: '#b52e43',
    colorText: '#182842',
    colorTextSecondary: '#4d6079',
    colorTextTertiary: '#566981',
    colorBorder: '#cdd9e7',
    colorBorderSecondary: '#e2e9f2',
    colorBgLayout: '#eef3fa',
    colorFillAlter: '#f4f7fc',
    borderRadius: 8,
    borderRadiusLG: 14,
    controlHeight: 36,
    fontFamily: 'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif',
  },
  components: {
    Button: { fontWeight: 600, defaultShadow: 'none', primaryShadow: 'none' },
    Card: { headerFontSize: 16, headerHeight: 56, bodyPadding: 20, bodyPaddingSM: 14 },
    Form: { itemMarginBottom: 16, labelColor: '#344760' },
    Table: { headerBg: '#eff4fb', headerColor: '#41536d', rowHoverBg: '#edf4ff', cellPaddingBlock: 12, cellPaddingInline: 14 },
    Tabs: { horizontalMargin: '0 0 18px 0' },
    Modal: { titleFontSize: 19 },
    Tag: { borderRadiusSM: 6 },
    Avatar: { colorTextPlaceholder: '#1746a8', colorBgContainer: '#e3edff' },
  },
};
