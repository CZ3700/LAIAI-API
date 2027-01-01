import { createContext } from 'react';
import { catalogueSymbol } from '../../utils/catalogueCurrency';

export const PortalCurrency = createContext(catalogueSymbol());
