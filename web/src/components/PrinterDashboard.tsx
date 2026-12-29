import { Show, createMemo, createSignal, onSettled } from "solid-js";
import { controlPrint, errorText, fetchDashboard, followPrinter, setChamberLight, setPrintSpeed } from "../api";
import { EMPTY_DASHBOARD } from "../lib/dashboard";
import { pb } from "../pocketbase";
import type { Dashboard, HomeAssistantGroup, Printer } from "../types";
import { CameraCard } from "./CameraCard";
import { ConnectionBanner } from "./ConnectionBanner";
import { DeviceControls } from "./DeviceControls";
import { FilamentSection } from "./FilamentSection";
import { HomeAssistantModal } from "./HomeAssistantModal";
import { JobCard } from "./JobCard";
import type { PrintCommand } from "./PrintControls";
import { PrinterHeader } from "./PrinterHeader";

const COMMAND_CONFIRM_TIMEOUT_MS = 8_000;
/** Pausing parks the toolhead first, so the state change lags the command. */
const PRINT_CONFIRM_TIMEOUT_MS = 20_000;
/** Reconnects usually take under a second; do not flash a warning for those. */
const DISCONNECT_GRACE_MS = 3_000;

/** Whether the printer's reported state shows the command took effect. */
function printCommandConfirmed(command: PrintCommand, data: Dashboard): boolean {
  const state = data.printer.state;
  switch (command.kind) {
    case "pause": return state === "PAUSE";
    case "resume": return state === "RUNNING";
    case "stop": return state !== "RUNNING" && state !== "PAUSE" && state !== "PREPARE";
    case "speed": return data.controls.print.speed_level === command.level;
  }
}

const PRINT_COMMAND_LABEL: Record<PrintCommand["kind"], string> = {
  pause: "pause",
  resume: "resume",
  stop: "stop",
  speed: "speed change",
};

const BROKER_MESSAGE: Partial<Record<Dashboard["printer"]["connection"], string>> = {
  unauthorized: "The printer connection was refused. An admin has to sign in to Bambu Lab again in Settings.",
  unreachable: "The printer connection is down. Trying again…",
};

interface PrinterDashboardProps {
  id: string;
  printers: Printer[];
  onSelect: (id: string) => void;
  mediaReady: boolean;
}

export function PrinterDashboard(props: PrinterDashboardProps) {
  // The parent recreates this component per printer.
  const id = props.id;
  const [dashboard, setDashboard] = createSignal<Dashboard>();
  const [connectionError, setConnectionError] = createSignal<string>();
  const [commandError, setCommandError] = createSignal<string>();
  const [lightOverride, setLightOverride] = createSignal<boolean>();
  const [lightPending, setLightPending] = createSignal(false);
  const [homeAssistantModal, setHomeAssistantModal] = createSignal<HomeAssistantGroup>();
  const [printPending, setPrintPending] = createSignal<PrintCommand>();
  let printTimer: number | undefined;
  let lightTimer: number | undefined;
  let lightRequest: AbortController | undefined;
  let disconnectTimer: number | undefined;
  let disposed = false;

  const data = createMemo(() => dashboard() ?? EMPTY_DASHBOARD);
  const isOnline = createMemo(() => data().printer.online && !connectionError());
  const lightOn = createMemo(() => lightOverride() ?? data().controls.light.on ?? false);
  const camera = createMemo(() => props.mediaReady ? data().camera : { ...data().camera, available: false });
  const cameraLive = createMemo(() => isOnline() && camera().available && Boolean(camera().player_url));
  const message = createMemo(() => commandError() ?? connectionError() ?? BROKER_MESSAGE[data().printer.connection]);

  const settleLight = () => {
    window.clearTimeout(lightTimer);
    lightRequest?.abort();
    lightRequest = undefined;
    setLightOverride(undefined);
    setLightPending(false);
  };

  const settlePrint = () => {
    window.clearTimeout(printTimer);
    setPrintPending(undefined);
  };

  const apply = (next: Dashboard) => {
    if (disposed) return;
    window.clearTimeout(disconnectTimer);
    disconnectTimer = undefined;
    setConnectionError(undefined);
    setDashboard(next);
    if (lightOverride() != null && next.controls.light.on === lightOverride()) settleLight();
    const pending = printPending();
    if (pending && printCommandConfirmed(pending, next)) settlePrint();
  };

  const refresh = async () => {
    try {
      apply(await fetchDashboard(id));
    } catch (error) {
      if (!disposed) setConnectionError(errorText(error));
    }
  };

  onSettled(() => {
    void refresh();
    const following = followPrinter(id, apply);
    following.catch((error) => { if (!disposed) setConnectionError(errorText(error)); });
    // The SDK reconnects by itself, and the server then sends the state again.
    pb.realtime.onDisconnect = (active) => {
      if (disposed || active.length === 0 || disconnectTimer != null) return;
      disconnectTimer = window.setTimeout(() => {
        disconnectTimer = undefined;
        setConnectionError("Lost the connection to the dashboard. Reconnecting…");
      }, DISCONNECT_GRACE_MS);
    };
    const onVisible = () => { if (document.visibilityState === "visible") void refresh(); };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      disposed = true;
      pb.realtime.onDisconnect = undefined;
      document.removeEventListener("visibilitychange", onVisible);
      void following.then((stop) => stop()).catch(() => undefined);
      window.clearTimeout(disconnectTimer);
      window.clearTimeout(printTimer);
      window.clearTimeout(lightTimer);
      lightRequest?.abort();
    };
  });

  const sendPrintCommand = async (command: PrintCommand) => {
    if (!data().capabilities.print_control || printPending()) return;
    setPrintPending(command);
    setCommandError(undefined);
    printTimer = window.setTimeout(() => {
      settlePrint();
      setCommandError(`Printer did not confirm the ${PRINT_COMMAND_LABEL[command.kind]}`);
    }, PRINT_CONFIRM_TIMEOUT_MS);
    try {
      if (command.kind === "speed") await setPrintSpeed(id, command.level);
      else await controlPrint(id, command.kind);
    } catch (error) {
      if (disposed || printPending() !== command) return;
      settlePrint();
      setCommandError(errorText(error));
    }
  };

  const toggleLight = async () => {
    if (!data().capabilities.light_control || lightPending()) return;
    const next = !lightOn();
    const request = new AbortController();
    lightRequest = request;
    setLightOverride(next);
    setLightPending(true);
    setCommandError(undefined);
    lightTimer = window.setTimeout(() => {
      settleLight();
      setCommandError("Printer did not confirm the light change");
    }, COMMAND_CONFIRM_TIMEOUT_MS);
    try {
      await setChamberLight(id, next, request.signal);
    } catch (error) {
      if (disposed || request.signal.aborted) return;
      settleLight();
      setCommandError(errorText(error));
    }
  };

  const retry = () => {
    setCommandError(undefined);
    void refresh();
  };

  return (
    <>
      <main class="dashboard">
        <PrinterHeader
          id={id}
          printer={data().printer}
          name={props.printers.find((printer) => printer.id === id)?.name ?? data().printer.name}
          online={isOnline()}
          connecting={!dashboard() || data().printer.connection === "connecting"}
          printers={props.printers}
          onSelect={props.onSelect}
        />
        <ConnectionBanner message={message()} onRetry={retry} />

        <div class="dashboard-grid">
          <div class="dashboard-column left">
            <div class="col-camera">
              <CameraCard camera={camera()} printerName={data().printer.name} live={cameraLive()} connecting={!dashboard()} />
            </div>
            <div class="col-filament">
              <FilamentSection filament={data().filament} />
            </div>
          </div>
          <div class="dashboard-column right">
            <div class="col-job">
              <JobCard job={data().job} mediaReady={props.mediaReady} />
            </div>
            <div class="col-controls">
              <DeviceControls
                printerId={id}
                controls={data().controls}
                printState={data().printer.state}
                printControlAvailable={isOnline() && data().capabilities.print_control}
                temperatureControlAvailable={isOnline() && data().capabilities.temperature_control}
                fanControlAvailable={isOnline() && data().capabilities.fan_control}
                printPending={printPending()}
                onPrintCommand={(command) => void sendPrintCommand(command)}
                lightControlAvailable={isOnline() && data().capabilities.light_control}
                lightOn={lightOn()}
                lightPending={lightPending()}
                onToggleLight={() => void toggleLight()}
                onOpenHomeAssistant={setHomeAssistantModal}
              />
            </div>
          </div>
        </div>
      </main>
      <Show when={homeAssistantModal()}>
        {(group) => <HomeAssistantModal group={group()} onClose={() => setHomeAssistantModal(undefined)} />}
      </Show>
    </>
  );
}
