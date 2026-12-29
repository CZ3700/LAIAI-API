import React from 'react';
import { Typography } from 'antd';

const { Title, Text } = Typography;

export interface PageHeaderProps {
  /** 页面主标题 */
  title: React.ReactNode;
  /** 页面副标题/解释说明文本 */
  description?: React.ReactNode;
  /** 头部右侧操作区（如按钮、操作组等） */
  extra?: React.ReactNode;
  /** 底部间距（默认 24px） */
  marginBottom?: number | string;
  /** 容器额外样式类名 */
  className?: string;
  /** 容器行内样式 */
  style?: React.CSSProperties;
  /** 标题行内样式覆盖 */
  titleStyle?: React.CSSProperties;
  /** 副标题行内样式覆盖 */
  descriptionStyle?: React.CSSProperties;
}

export const PageHeader: React.FC<PageHeaderProps> = ({
  title,
  description,
  extra,
  marginBottom = 24,
  className = '',
  style,
  titleStyle,
  descriptionStyle,
}) => {
  return (
    <div
      className={`flex flex-col sm:flex-row sm:flex-wrap sm:items-center justify-between gap-3 ${className}`}
      style={{ marginBottom, ...style }}
    >
      <div className="min-w-0 sm:flex-[1_1_18rem]">
        <Title
          level={2}
          style={{
            margin: 0,
            fontFamily: 'var(--ui-serif)',
            fontSize: 'clamp(24px, 2.2vw, 31px)',
            fontWeight: 600,
            overflowWrap: 'anywhere',
            color: 'var(--ui-ink)',
            letterSpacing: '-0.025em',
            lineHeight: 1.25,
            ...titleStyle,
          }}
        >
          {title}
        </Title>
        {description && (
          <Text
            style={{
              color: 'var(--ui-muted)',
              fontSize: 14,
              overflowWrap: 'anywhere',
              maxWidth: '72ch',
              marginTop: 4,
              display: 'block',
              lineHeight: 1.5,
              ...descriptionStyle,
            }}
          >
            {description}
          </Text>
        )}
      </div>
      {extra && <div className="flex items-center gap-2.5 min-w-0 max-w-full flex-wrap">{extra}</div>}
    </div>
  );
};

export default PageHeader;
