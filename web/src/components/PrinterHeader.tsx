import { For, Show } from "solid-js";
import type { Dashboard, Printer } from "../types";
import { Icon } from "./Icon";

interface PrinterHeaderProps {
  id: string;
  printer: Dashboard["printer"];
  name: string;
  online: boolean;
  connecting: boolean;
  printers: Printer[];
  onSelect: (id: string) => void;
}

export function PrinterHeader(props: PrinterHeaderProps) {
  return (
    <header class="topbar">
      <Icon name="panda" size={46} class="topbar-logo" />
      <div class="topbar-title">
        <div class="printer-title-row">
          <h1>{props.name}</h1>
          <Show when={props.printer.model}>
            <span class="model-pill">{props.printer.model}</span>
          </Show>
        </div>
        <div class={["online-row", { offline: !props.online }]}>
          <span class="online-dot" />
          <span>{props.online ? "Online" : props.connecting ? "Connecting" : "Offline"}</span>
        </div>
      </div>
      <Show when={props.printers.length > 1}>
        <select class="printer-select" aria-label="Printer" value={props.id} onChange={(event) => props.onSelect(event.currentTarget.value)}>
          <For each={props.printers} keyed={(printer) => printer.id}>
            {(printer) => <option value={printer().id}>{printer().name}</option>}
          </For>
        </select>
      </Show>
    </header>
  );
}
