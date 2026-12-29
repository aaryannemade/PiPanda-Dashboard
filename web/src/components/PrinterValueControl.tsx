import { createEffect, createMemo, createSignal, onCleanup } from "solid-js";

interface PrinterValueControlProps {
  label: string;
  unit: "°C" | "%";
  max: number;
  value: number | null;
  available: boolean;
  /** Fan telemetry is quantised to 0–15; targets are exact temperatures. */
  tolerance?: number;
  onSet: (value: number, signal: AbortSignal) => Promise<unknown>;
}

/** Wait for both command acceptance and live telemetry, not an optimistic value. */
export function PrinterValueControl(props: PrinterValueControlProps) {
  const [draft, setDraft] = createSignal<string>();
  const [pending, setPending] = createSignal<number>();
  const [accepted, setAccepted] = createSignal(false);
  const [message, setMessage] = createSignal("");
  const [failed, setFailed] = createSignal(false);
  let timer: number | undefined;
  let controller: AbortController | undefined;

  const clearTimer = () => {
    if (timer != null) window.clearTimeout(timer);
    timer = undefined;
  };

  const confirmed = createMemo(() => {
    const target = pending();
    const reported = props.value;
    if (target == null || !accepted() || reported == null) return false;
    // Never mistake a low running fan for an explicitly requested off state.
    return target === 0 ? reported === 0 : Math.abs(reported - target) <= (props.tolerance ?? 0);
  });
  createEffect(confirmed, (isConfirmed) => {
    if (!isConfirmed) return;
    clearTimer();
    setPending(undefined);
    setDraft(undefined);
    setMessage("Confirmed by printer");
  });

  onCleanup(() => {
    clearTimer();
    controller?.abort();
  });

  const send = async (value: number) => {
    if (!props.available || pending() != null) return;
    if (!Number.isInteger(value) || value < 0 || value > props.max) {
      setFailed(true);
      setMessage(`Enter a whole number from 0 to ${props.max} ${props.unit}`);
      return;
    }
    const request = new AbortController();
    controller = request;
    setAccepted(false);
    setPending(value);
    setFailed(false);
    setMessage("Waiting for printer…");
    timer = window.setTimeout(() => {
      request.abort();
      setPending(undefined);
      setFailed(true);
      setMessage("Not confirmed. Check the printer before retrying.");
      timer = undefined;
    }, 20_000);
    try {
      await props.onSet(value, request.signal);
      if (!request.signal.aborted) setAccepted(true);
    } catch (error) {
      if (request.signal.aborted) return;
      clearTimer();
      setPending(undefined);
      setFailed(true);
      setMessage(error instanceof Error ? error.message : "Could not control printer");
    }
  };

  return (
    <form class="printer-value-control" aria-busy={pending() != null ? "true" : "false"} onSubmit={(event) => {
      event.preventDefault();
      const raw = draft() ?? (props.value == null ? "" : String(Math.round(props.value)));
      void send(raw.trim() === "" ? NaN : Number(raw));
    }}>
      <label>
        <span>{props.label} ({props.unit})</span>
        <input
          type="number" min="0" max={props.max} step="1" required
          value={draft() ?? (props.value == null ? "" : Math.round(props.value))}
          disabled={!props.available || pending() != null}
          onInput={(event) => {
            setDraft(event.currentTarget.value);
            setMessage("");
            setFailed(false);
          }}
        />
      </label>
      <div class="printer-value-actions">
        <button type="submit" disabled={!props.available || pending() != null}>Set</button>
        <button type="button" disabled={!props.available || pending() != null} onClick={() => {
          setDraft("0");
          void send(0);
        }}>Off</button>
      </div>
      <p class={["printer-value-feedback", { error: failed() }]} role={failed() ? "alert" : "status"}>
        {message() || (!props.available ? "Printer offline or signing unavailable" : "")}
      </p>
    </form>
  );
}
