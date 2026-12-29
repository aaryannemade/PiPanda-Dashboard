import { For, Show, onCleanup, onMount } from "solid-js";
import { Portal } from "solid-js/web";
import { setPrinterFan, setPrinterTemperature } from "../api";
import type { Dashboard, Heater, PrinterFan } from "../types";
import { PrinterValueControl } from "./PrinterValueControl";
import { Icon } from "./Icon";

export type PrinterControlGroup = "temperature" | "fan";

interface PrinterControlsModalProps {
  printerId: string;
  group: PrinterControlGroup;
  controls: Dashboard["controls"];
  available: boolean;
  onClose: () => void;
  onOpenHomeAssistant: () => void;
}

const HEATERS: { id: Heater; name: string; max: number }[] = [
  { id: "nozzle", name: "Nozzle", max: 300 },
  { id: "bed", name: "Bed", max: 100 },
];
const FANS: { id: PrinterFan; name: string; field: keyof Dashboard["controls"]["fans"] }[] = [
  { id: "part", name: "Part", field: "cooling_percent" },
  { id: "aux", name: "Aux", field: "aux_percent" },
  { id: "chamber", name: "Chamber", field: "chamber_percent" },
];

export function PrinterControlsModal(props: PrinterControlsModalProps) {
  let dialog!: HTMLDialogElement;
  let closeButton!: HTMLButtonElement;
  const temperatures = () => props.group === "temperature";

  onMount(() => {
    const previousOverflow = document.body.style.overflow;
    const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : undefined;
    document.body.style.overflow = "hidden";
    // Native modal dialogs provide background inertness and focus restoration
    // without interfering with the Home Assistant dialog.
    dialog.showModal();
    closeButton.focus();
    onCleanup(() => {
      dialog.close();
      document.body.style.overflow = previousOverflow;
      previousFocus?.focus();
    });
  });

  return (
    <Portal>
      {/* Firefox does not render backdrop-filter on native ::backdrop. Keep the
          visual layer in the page; the native dialog still handles inertness. */}
      <div class="printer-controls-backdrop" aria-hidden="true" />
      <dialog ref={dialog} class="ha-modal printer-controls-dialog" aria-labelledby="printer-controls-title"
        onCancel={(event) => { event.preventDefault(); props.onClose(); }}
        onKeyDown={(event) => {
          if (event.key !== "Tab") return;
          const focusable = dialog.querySelectorAll<HTMLElement>("button:not(:disabled), input:not(:disabled)");
          const first = focusable[0];
          const last = focusable[focusable.length - 1];
          if (event.shiftKey && document.activeElement === first) {
            event.preventDefault();
            last?.focus();
          } else if (!event.shiftKey && document.activeElement === last) {
            event.preventDefault();
            first?.focus();
          }
        }}
        onClick={(event) => { if (event.target === event.currentTarget) props.onClose(); }}>
        <div class="printer-controls-popup">
          <header class="ha-modal-head">
            <div>
              <span class="ha-modal-kicker">Printer</span>
              <h2 id="printer-controls-title">{temperatures() ? "Temperature" : "Fans"}</h2>
              <p>{temperatures() ? "Set nozzle and bed targets." : "Adjust the printer’s cooling fans."}</p>
            </div>
            <button ref={closeButton} type="button" class="ha-modal-close" onClick={props.onClose}>Close</button>
          </header>
          <div class="ha-entity-list printer-popup-controls">
            <Show when={temperatures()} fallback={
              <For each={FANS}>{(fan) => (
                <section class="ha-entity-row printer-popup-zone">
                  <div class="ha-entity-main">
                    <div class="ha-entity-icon"><Icon name="fan" size={22} /></div>
                    <h3>{fan.name} fan</h3>
                    <span class="printer-popup-reading">{props.controls.fans[fan.field] == null ? "—" : `${props.controls.fans[fan.field]}%`}</span>
                  </div>
                  <PrinterValueControl label={`${fan.name} fan speed`} unit="%" max={100} tolerance={7}
                    value={props.controls.fans[fan.field]} available={props.available}
                    onSet={(value, signal) => setPrinterFan(props.printerId, fan.id, value, signal)} />
                </section>
              )}</For>
            }>
              <For each={HEATERS}>{(heater) => (
                <section class="ha-entity-row printer-popup-zone">
                  <div class="ha-entity-main">
                    <div class="ha-entity-icon"><Icon name="thermometer" size={22} /></div>
                    <h3>{heater.name}</h3>
                    <span class="printer-popup-reading">{props.controls.temperatures[heater.id].current == null ? "—" : `${Math.round(props.controls.temperatures[heater.id].current!)}°C`}<small>current</small></span>
                  </div>
                  <PrinterValueControl label={`${heater.name} target`} unit="°C" max={heater.max}
                    value={props.controls.temperatures[heater.id].target} available={props.available}
                    onSet={(value, signal) => setPrinterTemperature(props.printerId, heater.id, value, signal)} />
                  <p class="printer-control-note">0–{heater.max}°C · 0 turns the heater off</p>
                </section>
              )}</For>
            </Show>
            <p class="printer-control-note">{temperatures()
              ? "Changes apply to the current print too."
              : "Speeds are approximate. Print instructions may override manual changes."}</p>
          </div>
          <footer class="ha-modal-foot">
            <span>Home Assistant</span>
            <button type="button" class="settings-button ghost" onClick={props.onOpenHomeAssistant}>
              {temperatures() ? "Home temperatures" : "Home fans"}
            </button>
          </footer>
        </div>
      </dialog>
    </Portal>
  );
}
