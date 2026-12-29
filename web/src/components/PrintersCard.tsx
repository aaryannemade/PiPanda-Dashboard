import { For, Show, createSignal } from "solid-js";
import { createAction } from "../lib/action";
import { printers } from "../pocketbase";
import type { Printer } from "../types";
import { Feedback } from "./Feedback";

function PrinterForm(props: { printer: Printer; onChanged: () => void }) {
  const action = createAction();
  // Only edited fields are kept, so a change made elsewhere still shows up.
  const [draft, setDraft] = createSignal<Partial<Printer>>({});
  const [confirming, setConfirming] = createSignal(false);
  const value = <K extends keyof Printer>(key: K) => (draft()[key] ?? props.printer[key]) as Printer[K];
  const edit = (change: Partial<Printer>) => setDraft((current) => ({ ...current, ...change }));

  const save = (event: Event) => {
    event.preventDefault();
    void action.run(async () => {
      const change = { ...draft() };
      // The address field is hidden then, so a mistake in it could not be fixed.
      if (value("transport") === "cloud") delete change.host;
      await printers().update(props.printer.id, change);
      setDraft({});
      props.onChanged();
      return "Saved.";
    });
  };

  return (
    <details class="printer-settings">
      <summary>
        <span class="device-name">{props.printer.name}</span>
        <span class={`settings-pill ${props.printer.enabled ? "ok" : "idle"}`}>{props.printer.enabled ? "On" : "Off"}</span>
      </summary>
      <Feedback action={action} />
      <form class="settings-form" onSubmit={save}>
        <label>
          <span>Name</span>
          <input type="text" required maxlength="100" value={value("name")} onInput={(event) => edit({ name: event.currentTarget.value })} />
        </label>
        <label>
          <span>Connection</span>
          <select value={value("transport")} onChange={(event) => edit({ transport: event.currentTarget.value as Printer["transport"] })}>
            <option value="cloud">Bambu Lab cloud</option>
            <option value="lan">Directly on the local network</option>
          </select>
        </label>
        <Show when={value("transport") === "lan"}>
          <label>
            <span>Printer address</span>
            <input type="text" required placeholder="192.168.1.50" value={value("host")} onInput={(event) => edit({ host: event.currentTarget.value.trim() })} />
          </label>
        </Show>
        <label>
          <span>Camera stream (empty for no camera)</span>
          <input type="text" placeholder="p1s" value={value("camera_stream")} onInput={(event) => edit({ camera_stream: event.currentTarget.value.trim() })} />
        </label>
        <label class="settings-checkbox">
          <input type="checkbox" checked={value("enabled")} onChange={(event) => edit({ enabled: event.currentTarget.checked })} />
          <span>Connect to this printer</span>
        </label>
        <div class="settings-actions">
          <button type="button" class="settings-button ghost danger" disabled={action.busy()} onClick={() => {
            if (!confirming()) {
              setConfirming(true);
              return;
            }
            void action.run(async () => {
              await printers().delete(props.printer.id);
              props.onChanged();
            });
          }}>{confirming() ? "Really remove?" : "Remove"}</button>
          <button type="submit" class="settings-button" disabled={action.busy() || Object.keys(draft()).length === 0}>
            {action.busy() ? "Saving…" : "Save"}
          </button>
        </div>
      </form>
    </details>
  );
}

export function PrintersCard(props: { printers: Printer[]; onChanged: () => void }) {
  return (
    <section class="settings-card" aria-label="Printers">
      <h2>Printers</h2>
      <Show when={props.printers.length > 0} fallback={<p class="settings-muted">Printers appear here once you sign in to Bambu Lab.</p>}>
        {/* The key keeps a form and its edits when the list reloads. */}
        <For each={props.printers} keyed={(printer) => printer.id}>
          {(printer) => <PrinterForm printer={printer()} onChanged={props.onChanged} />}
        </For>
      </Show>
    </section>
  );
}
