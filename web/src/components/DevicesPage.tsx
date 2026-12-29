import { Show, createMemo, createSignal, useContext } from "solid-js";
import { PrintersContext } from "../lib/printers";
import { ConnectionBanner } from "./ConnectionBanner";
import { EmptyDashboard } from "./EmptyDashboard";
import { PrinterDashboard } from "./PrinterDashboard";

const SELECTED_KEY = "pipanda:printer";

export function DevicesPage() {
  const printers = useContext(PrintersContext);
  const [selected, setSelected] = createSignal(localStorage.getItem(SELECTED_KEY));
  const enabled = createMemo(() => (printers.list() ?? []).filter((printer) => printer.enabled));
  const currentId = createMemo(() => (enabled().find((printer) => printer.id === selected()) ?? enabled()[0])?.id);

  const select = (id: string) => {
    localStorage.setItem(SELECTED_KEY, id);
    setSelected(id);
  };

  return (
    <Show when={currentId()} keyed fallback={
      <main class="dashboard">
        <ConnectionBanner message={printers.error()} onRetry={printers.reload} />
        <Show when={printers.list()}>
          {(list) => <EmptyDashboard disabled={list().length > 0} />}
        </Show>
      </main>
    }>
      {(id) => <PrinterDashboard id={id} printers={enabled()} onSelect={select} mediaReady={printers.mediaReady()} />}
    </Show>
  );
}
