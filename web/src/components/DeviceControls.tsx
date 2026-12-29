import { Show, createSignal } from "solid-js";
import type { Dashboard } from "../types";
import type { HomeAssistantGroup } from "../types";
import { Icon } from "./Icon";
import { PrintControls, type PrintCommand } from "./PrintControls";
import { PrinterControlsModal, type PrinterControlGroup } from "./PrinterControlsModal";

interface DeviceControlsProps {
  printerId: string;
  controls: Dashboard["controls"];
  printState: string | null;
  printControlAvailable: boolean;
  temperatureControlAvailable: boolean;
  fanControlAvailable: boolean;
  printPending: PrintCommand | undefined;
  onPrintCommand: (command: PrintCommand) => void;
  lightControlAvailable: boolean;
  lightOn: boolean;
  lightPending: boolean;
  onToggleLight: () => void;
  onOpenHomeAssistant: (group: HomeAssistantGroup) => void;
}

function measurement(value: number | null, suffix = ""): string {
  return value == null ? "—" : `${Math.round(value)}${suffix}`;
}

export function DeviceControls(props: DeviceControlsProps) {
  const [popup, setPopup] = createSignal<PrinterControlGroup>();
  const openOnKey = (event: KeyboardEvent, group: PrinterControlGroup) => {
    if (event.key !== "Enter" && event.key !== " ") return;
    event.preventDefault();
    setPopup(group);
  };
  return (
    <section class="content-section controls-section">
      <div class="section-heading">
        <h2>Device Control</h2>
      </div>
      <PrintControls
        state={props.printState}
        speedLevel={props.controls.print.speed_level}
        available={props.printControlAvailable}
        pending={props.printPending}
        onCommand={props.onPrintCommand}
      />
      <div class="control-layout">
        <article class="nozzle-card panel interactive-panel" role="button" tabindex={0}
          aria-label="Temperature controls" aria-haspopup="dialog"
          onClick={(event) => { event.currentTarget.focus(); setPopup("temperature"); }}
          onKeyDown={(event) => openOnKey(event, "temperature")}>
          <div class="card-label">Temperature<Icon name="chevron" size={16} /></div>
          <div class="nozzle-content">
            <div class="temperature-zones">
              <div class="temperature-zone">
                <span>Nozzle</span>
                <div class="temperature-reading">
                  <strong>{measurement(props.controls.temperatures.nozzle.current)}</strong>
                  <small>/{measurement(props.controls.temperatures.nozzle.target, "°C")}</small>
                </div>
              </div>
              <div class="temperature-zone">
                <span>Bed</span>
                <div class="temperature-reading">
                  <strong>{measurement(props.controls.temperatures.bed.current)}</strong>
                  <small>/{measurement(props.controls.temperatures.bed.target, "°C")}</small>
                </div>
              </div>
            </div>
            <div class="nozzle-visual" aria-hidden="true">
              <span class="filament-line" />
              <span class="heat-block"><i /></span>
              <span class="nozzle-tip" />
            </div>
          </div>
          <div class="diameter-note">{props.controls.extruder.nozzle_diameter ? `${props.controls.extruder.nozzle_diameter} mm nozzle` : "Nozzle size unavailable"}</div>
        </article>

        <div class="control-stack">
          <article class="light-card panel interactive-panel">
            <button type="button" class="card-open-button" onClick={() => props.onOpenHomeAssistant("light")}>
              <span class="card-label">Light</span>
              <strong>{props.controls.light.on == null ? "Unknown" : props.lightOn ? "On" : "Off"}</strong>
            </button>
            <button
              class="switch"
              classList={{ enabled: props.lightOn, pending: props.lightPending }}
              type="button"
              role="switch"
              aria-checked={props.lightOn}
              aria-label="Chamber light"
              disabled={!props.lightControlAvailable || props.lightPending}
              onClick={props.onToggleLight}
            ><span /></button>
          </article>
          <article class="motion-card panel unavailable">
            <div class="card-label">Motion</div>
            <strong>XYZ</strong>
            <span>Controls unavailable</span>
          </article>
        </div>
      </div>

      <div class="telemetry-strip panel interactive-panel" role="button" tabindex={0}
        aria-label="Fan controls" aria-haspopup="dialog"
        onClick={(event) => { event.currentTarget.focus(); setPopup("fan"); }}
        onKeyDown={(event) => openOnKey(event, "fan")}>
        <div><Icon name="fan" size={20} /><span>Part</span><strong>{measurement(props.controls.fans.cooling_percent, "%")}</strong></div>
        <div><Icon name="fan" size={20} /><span>Aux</span><strong>{measurement(props.controls.fans.aux_percent, "%")}</strong></div>
        <div><Icon name="fan" size={20} /><span>Chamber</span><strong>{measurement(props.controls.fans.chamber_percent, "%")}</strong></div>
      </div>
      <Show when={popup()} keyed>{(group) => (
        <PrinterControlsModal printerId={props.printerId} group={group} controls={props.controls}
          available={group === "temperature" ? props.temperatureControlAvailable : props.fanControlAvailable}
          onClose={() => setPopup(undefined)}
          onOpenHomeAssistant={() => {
            setPopup(undefined);
            props.onOpenHomeAssistant(group);
          }} />
      )}</Show>
    </section>
  );
}
