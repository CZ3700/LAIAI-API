import { createContext } from 'react';
import { currencyFormatter } from '../Console/displayCurrency';

// Share one profile subscription across search, the provider menu and all rows.
export const PortalCurrency = createContext(currencyFormatter('USD', null));
