import { create } from 'zustand';

/**
 * Asks the Wi-Fi card's bottom panel (« Gérer », #108) to open or close from
 * another screen: « Voici les appareils » opens it again (show), and a way
 * out of it to another tab closes it first (hide): a Paper Portal is drawn
 * above every tab (#134).
 *
 * Whether the panel is open belongs to the card on the Wi-Fi screen (#145),
 * not to this store: `open` is a request the card takes once, then drops, so
 * the panel never opens again by itself when the card comes back after a
 * switch between home and the relay. `closes` counts the requests to close.
 */
export const useLockPanel = create<{ open: boolean; closes: number; show: () => void; hide: () => void }>((set) => ({
  open: false,
  closes: 0,
  show: () => set({ open: true }),
  hide: () => set((s) => ({ open: false, closes: s.closes + 1 })),
}));
