import { useEffect, useState } from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import { walletReturnPath } from './walletRecords';

const orderKey = 'laiai_payment_return_order';

export function rememberPaymentOrder(order: string) {
  // Stripe redirects successful and cancelled payments to the same bare /app.
  // Retain only the order number for this tab, never a gateway URL or proof.
  try { sessionStorage.setItem(orderKey, order); } catch { /* The wallet will still refresh. */ }
}

export function PaymentReturn() {
  const { search } = useLocation();
  const [target] = useState(() => {
    let order = '';
    try { order = sessionStorage.getItem(orderKey) || ''; } catch { /* Use gateway parameters. */ }
    return walletReturnPath(search, order);
  });
  useEffect(() => {
    try { sessionStorage.removeItem(orderKey); } catch { /* No pending return to clear. */ }
  }, []);
  return <Navigate to={target} replace />;
}
