import { useNavigation } from 'expo-router';
import { useEffect } from 'react';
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

/**
 * Whether a screen was opened from the panel (#146): « Appareils de la
 * maison », « Réseaux des visiteurs », or the first reservation (D12).
 */
export const fromPanel = (then: string | undefined) => then === 'panel' || then === 'reserve';

/**
 * A screen opened from the panel opens it again when it is left, whichever
 * way (back, « Autoriser ces N appareils »): the card then reads the
 * reservation's preview again (#146). `removed` comes once the screen has
 * unmounted, after its effects' cleanup: the listener is dropped a moment
 * later, as the router asks.
 */
export function useBackToPanel(then: string | undefined) {
  const navigation = useNavigation();
  const back = fromPanel(then);
  useEffect(() => {
    if (!back) return;
    const off = navigation.addListener('removed', () => useLockPanel.getState().show());
    return () => queueMicrotask(off);
  }, [navigation, back]);
}
