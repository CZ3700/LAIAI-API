import { create } from 'zustand';
import type { Client } from './requests';

export const clients: Client[] = ['cURL', 'Python', 'JavaScript'];

interface ApiPreferences {
  client: Client;
  protocol: string;
  setClient: (client: Client) => void;
  setProtocol: (protocol: string) => void;
}

// Share display preferences within this tab. Request text stays in its editor.
export const useApiPreferences = create<ApiPreferences>(set => ({
  client: 'cURL',
  protocol: 'OpenAI',
  setClient: client => set({ client }),
  setProtocol: protocol => set({ protocol }),
}));
