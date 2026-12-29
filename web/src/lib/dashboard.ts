import type { Dashboard } from "../types";

export const EMPTY_DASHBOARD: Dashboard = {
  api_version: 2,
  printer: { id: "", serial: "", name: "", model: "", online: false, connection: "connecting", state: null, wifi_signal: null, error_code: null, active_alerts: null },
  camera: { available: false, player_url: null, stream_name: "" },
  job: { name: null, profile: null, thumbnail_url: null, state: null, result: null, progress_percent: null, remaining_minutes: null, layer: null, total_layers: null },
  controls: {
    temperatures: { nozzle: { current: null, target: null }, bed: { current: null, target: null }, chamber: { current: null, target: null } },
    fans: { cooling_percent: null, aux_percent: null, chamber_percent: null },
    light: { on: null },
    print: { speed_level: null },
    extruder: { nozzle_diameter: null },
  },
  filament: { ams: null, external_spool: null },
  capabilities: { light_control: false, print_control: false, temperature_control: false, fan_control: false },
};
