import { createSignal } from "solid-js";
import { errorText } from "../api";

/** Runs one action at a time and keeps its outcome for the card to show. */
export function createAction() {
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal<string>();
  const [notice, setNotice] = createSignal<string>();

  /** `action` may return a message to show when it succeeds. */
  const run = async (action: () => Promise<string | void>) => {
    if (busy()) return;
    setBusy(true);
    setError(undefined);
    setNotice(undefined);
    try {
      setNotice((await action()) || undefined);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return { busy, error, notice, run };
}

export type Action = ReturnType<typeof createAction>;
