import { dashboardScope } from './dashboardScope';
import React, { useEffect, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useDisplayCurrency } from '../Console/useDisplayCurrency';
import { displayTrend } from './displayCosts';
import request from '../../utils/request';
import type { ModelTrend30dResponse } from '../../types';
import ModelDistribution30d from './ModelDistribution30d';

const ModelDistribution30dPage: React.FC<{ basePath?: string }> = ({ basePath = '' }) => {
  const navigate = useNavigate();
  const money = useDisplayCurrency(!basePath);
  const currencySymbol = money.symbol;
  const [rawData, setData] = useState<ModelTrend30dResponse | null>(null);
  const data = useMemo(() => displayTrend(rawData, money), [rawData, money]);
  const [loading, setLoading] = useState(true);
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    request.get<ModelTrend30dResponse, ModelTrend30dResponse>('/dashboard/models_30d', { params: dashboardScope(basePath) })
      .then(res => {
        if (!cancelled) setData(res);
      })
      .catch(() => {
        if (!cancelled) setData(null);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [basePath, retry]);

  const backTo = basePath + '/dashboard';

  return (
    <ModelDistribution30d
      basePath={basePath}
      data={data}
      loading={loading}
      currencySymbol={currencySymbol}
      onBack={() => navigate(backTo)}
      onRetry={() => setRetry(value => value + 1)}
    />
  );
};

export default ModelDistribution30dPage;
