import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';

/**
 * Whether the screen around a component is the one on display (#155): a
 * tab behind another, or under a screen pushed on top, is not. Its periodic
 * reads wait meanwhile (features/cadence.ts). Outside a navigator (a screen
 * of the root stack, a test) it counts as visible.
 */
export const ScreenVisible = createContext(true);

export function useScreenVisible(): boolean {
  return useContext(ScreenVisible);
}

/** What a navigator hands a screen's layout: enough to follow its focus. */
type Focusable = {
  isFocused(): boolean;
  addListener(event: 'focus' | 'blur', cb: () => void): () => void;
};

/** A tab's layout (the navigator's screenLayout): visible while it has the focus. */
export function VisibleWhileFocused({ navigation, children }: { navigation: Focusable; children: ReactNode }) {
  const [focused, setFocused] = useState(() => navigation.isFocused());
  useEffect(() => {
    const onFocus = navigation.addListener('focus', () => setFocused(true));
    const onBlur = navigation.addListener('blur', () => setFocused(false));
    return () => {
      onFocus();
      onBlur();
    };
  }, [navigation]);
  return <ScreenVisible.Provider value={focused}>{children}</ScreenVisible.Provider>;
}
