export interface User {
  id: string;
  email: string;
  name: string;
  role: "admin" | "member";
}

/** A stored printer. Its access code is never sent to the browser. */
export interface Printer {
  id: string;
  bambu_account: string;
  serial: string;
  name: string;
  model: string;
  transport: "cloud" | "lan";
  host: string;
  camera_stream: string;
  enabled: boolean;
}

export interface Dashboard {
  api_version: number;
  printer: {
    id: string;
    serial: string;
    name: string;
    model: string;
    /** The printer itself is reporting. */
    online: boolean;
    /** The broker connection, which can be up while the printer is off. */
    connection: "connecting" | "connected" | "unauthorized" | "unreachable";
    state: string | null;
    wifi_signal: string | null;
    error_code: number | null;
    active_alerts: number | null;
  };
  camera: {
    available: boolean;
    player_url: string | null;
    stream_name: string;
  };
  job: {
    name: string | null;
    profile: string | null;
    thumbnail_url: string | null;
    state: string | null;
    result: "success" | "failed" | null;
    progress_percent: number | null;
    remaining_minutes: number | null;
    layer: number | null;
    total_layers: number | null;
  };
  controls: {
    temperatures: {
      nozzle: Temperature;
      bed: Temperature;
      chamber: Temperature;
    };
    fans: {
      cooling_percent: number | null;
      aux_percent: number | null;
      chamber_percent: number | null;
    };
    light: { on: boolean | null };
    print: { speed_level: SpeedLevel | null };
    extruder: { nozzle_diameter: string | null };
  };
  filament: {
    ams: AmsState | null;
    external_spool: AmsTray | null;
  };
  capabilities: {
    light_control: boolean;
    print_control: boolean;
    temperature_control: boolean;
    fan_control: boolean;
  };
}

export interface BambuAccount {
  id: string;
  account: string;
  region: "global" | "china";
  expires_at: string;
  signing_expires_at: string | null;
}

export interface BambuDevice {
  serial: string;
  name: string;
  model: string;
  online: boolean;
  added: boolean;
}

/** `flow` identifies a login that still needs a code. */
export type BambuLogin =
  | { result: "authenticated"; account_id: string }
  | { result: "code_required" | "tfa_required"; flow: string };

export type SpeedLevel = "silent" | "standard" | "sport" | "ludicrous";

export type PrintAction = "pause" | "resume" | "stop";
export type Heater = "nozzle" | "bed";
export type PrinterFan = "part" | "aux" | "chamber";

export interface Temperature {
  current: number | null;
  target: number | null;
}

export interface AmsState {
  ams?: AmsUnit[];
  tray_now?: string;
  tray_pre?: string;
  tray_tar?: string;
}

export interface AmsUnit {
  id?: string;
  humidity?: string | number;
  temp?: string | number;
  tray?: AmsTray[];
}

export interface AmsTray {
  id?: string;
  tray_type?: string;
  tray_color?: string;
  tray_sub_brands?: string;
  remain?: number | string;
  tray_info_idx?: string;
}

/** Entity ids grouped by the role the user assigned them. */
export interface HomeAssistantEntities {
  light: string[];
  temperature: string[];
  fan: string[];
}

/**
 * The stored Home Assistant configuration. The access token is deliberately
 * absent: the backend never hands it back, so an edit that does not change it
 * simply omits it.
 */
export interface HomeAssistantConfig {
  configured: boolean;
  base_url: string | null;
  entities: HomeAssistantEntities;
}

export type HomeAssistantGroup = "light" | "temperature" | "fan";

export interface HomeAssistantEntityState {
  entity_id: string;
  group: HomeAssistantGroup;
  name: string;
  state: string;
  available: boolean;
  unit: string | null;
  value: number | null;
  on: boolean | null;
  brightness_percent: number | null;
  supports_brightness: boolean;
  percentage: number | null;
  supports_percentage: boolean;
}

/**
 * One MakerWorld model, already projected down by the backend from the ~45
 * fields the upstream search returns.
 */
export interface MakerworldModel {
  id: number;
  title: string;
  /** CDN cover at full size, or "" when the design has no render. */
  cover: string;
  creator: string;
  like_count: number;
  download_count: number;
  print_count: number;
  collection_count: number;
  nsfw: boolean;
  /** Public page on makerworld.com. */
  url: string;
}

export interface MakerworldPage {
  /** Capped upstream at 10000, so treat it as "at least this many". */
  total: number;
  offset: number;
  count: number;
  models: MakerworldModel[];
}

export interface MakerworldDetail {
  model: MakerworldModel;
  /** Description as HTML. Rendered as text; never assigned to innerHTML. */
  summary_html: string;
  license: string;
  tags: string[];
  categories: string[];
  instance_count: number;
  comment_count: number;
  /** Maker-uploaded gallery images, capped at 12 upstream. The cover is not
   * included; the frontend prepends it so the gallery is usable before this
   * fetch resolves. */
  pictures: string[];
}
