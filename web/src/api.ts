import { ClientResponseError, type SendOptions } from "pocketbase";
import { pb } from "./pocketbase";
import type { BambuAccount, BambuDevice, BambuLogin, Dashboard, Heater, HomeAssistantConfig, HomeAssistantEntities, HomeAssistantEntityState, HomeAssistantGroup, MakerworldDetail, MakerworldPage, PrintAction, PrinterFan, SpeedLevel } from "./types";

/** Carries the backend's stable error code alongside its message. */
export class ApiError extends Error {
  readonly code: string;
  readonly status: number;

  constructor(message: string, code: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.code = code;
    this.status = status;
  }
}

/** Turns an SDK error into a message for people, including field errors. */
export function toApiError(error: unknown): unknown {
  if (!(error instanceof ClientResponseError) || error.isAbort) return error;
  if (error.status === 0) return new ApiError("The dashboard server could not be reached", "unreachable", 0);
  const data = error.response.data as Record<string, unknown> | undefined;
  const code = typeof data?.code === "string" ? data.code : "http_error";
  const field = Object.entries(data ?? {}).find(([, value]) => typeof (value as { message?: unknown })?.message === "string");
  const message = field ? `${field[0]}: ${(field[1] as { message: string }).message}` : error.response.message;
  return new ApiError(message || `Request failed (${error.status})`, code, error.status);
}

export function errorText(error: unknown): string {
  const known = toApiError(error);
  return known instanceof Error ? known.message : "Something went wrong";
}

async function request<T>(path: string, options: SendOptions = {}): Promise<T> {
  try {
    return await pb.send<T>(`/api/v1${path}`, { cache: "no-store", ...options });
  } catch (error) {
    throw toApiError(error);
  }
}

const post = <T>(path: string, body?: unknown, signal?: AbortSignal) =>
  request<T>(path, { method: "POST", body: body as SendOptions["body"], signal });

export function fetchHealth(): Promise<{ status: string; setup_required: boolean }> {
  return request("/health");
}

/** Sets the cookie that lets the camera frame and print images load. */
export function openMediaSession(): Promise<{ expires_in: number }> {
  return post("/media-session");
}

// --- Printer --------------------------------------------------------------

type Accepted = Promise<{ accepted: boolean }>;

const printerPath = (id: string, action: string) => `/printers/${encodeURIComponent(id)}/${action}`;

export function fetchDashboard(id: string): Promise<Dashboard> {
  return request(printerPath(id, "dashboard"));
}

/**
 * Follows a printer live. The current state arrives right after subscribing,
 * and again after every reconnect.
 */
export function followPrinter(id: string, onUpdate: (data: Dashboard) => void): Promise<() => Promise<void>> {
  return pb.realtime.subscribe(`live/${id}`, onUpdate);
}

export function setChamberLight(id: string, on: boolean, signal?: AbortSignal): Accepted {
  return post(printerPath(id, "light"), { mode: on ? "on" : "off" }, signal);
}

export function controlPrint(id: string, action: PrintAction): Accepted {
  return post(printerPath(id, "print"), { action });
}

export function setPrintSpeed(id: string, level: SpeedLevel): Accepted {
  return post(printerPath(id, "speed"), { level });
}

export function setPrinterTemperature(id: string, heater: Heater, target: number, signal?: AbortSignal): Accepted {
  return post(printerPath(id, "temperature"), { heater, target }, signal);
}

export function setPrinterFan(id: string, fan: PrinterFan, percent: number, signal?: AbortSignal): Accepted {
  return post(printerPath(id, "fan"), { fan, percent }, signal);
}

// --- Bambu Lab accounts ---------------------------------------------------

export interface BambuCredentials {
  account: string;
  password?: string;
  region: "global" | "china";
  /** For accounts without a password: send a code instead. */
  code_login: boolean;
}

export function bambuLogin(body: BambuCredentials): Promise<BambuLogin> {
  return post("/bambu/login", body);
}

export function bambuVerify(flow: string, code: string): Promise<BambuLogin> {
  return post("/bambu/verify", { flow, code });
}

export async function fetchBambuAccounts(): Promise<BambuAccount[]> {
  return (await request<{ accounts: BambuAccount[] }>("/bambu/accounts")).accounts;
}

export async function fetchBambuDevices(account: string): Promise<BambuDevice[]> {
  return (await request<{ devices: BambuDevice[] }>(`/bambu/accounts/${account}/devices`)).devices;
}

export function addPrinter(account: string, serial: string): Promise<{ id: string }> {
  return post(`/bambu/accounts/${account}/printers`, { serial });
}

export function renewSigning(account: string): Promise<{ expires_at: string }> {
  return post(`/bambu/accounts/${account}/signing`);
}

// --- Home Assistant -------------------------------------------------------

export function fetchHomeAssistant(): Promise<HomeAssistantConfig> {
  return request("/homeassistant");
}

/**
 * The backend checks the connection before it stores anything. Leave `token`
 * out to keep the stored one; a new address needs it again.
 */
export function saveHomeAssistant(config: { base_url: string; token?: string; entities: HomeAssistantEntities }): Promise<HomeAssistantConfig> {
  return request("/homeassistant", { method: "PUT", body: config });
}

export function testHomeAssistant(): Promise<{ ok: boolean }> {
  return post("/homeassistant/test");
}

export function disconnectHomeAssistant(): Promise<unknown> {
  return request("/homeassistant", { method: "DELETE" });
}

export async function fetchHomeAssistantEntities(): Promise<HomeAssistantEntityState[]> {
  return (await request<{ entities: HomeAssistantEntityState[] }>("/homeassistant/entities")).entities;
}

export function controlHomeAssistantEntity(command: {
  group: Exclude<HomeAssistantGroup, "temperature">;
  entity_id: string;
  on?: boolean;
  percentage?: number;
}): Accepted {
  return post("/homeassistant/control", command);
}

// --- MakerWorld -----------------------------------------------------------

/** How many models one page requests. The backend caps this at 48. */
export const MAKERWORLD_PAGE_SIZE = 24;

/** An empty `keyword` returns the newest models instead of searching. */
export function fetchMakerworldModels(
  params: { keyword?: string; offset?: number; limit?: number },
  signal?: AbortSignal,
): Promise<MakerworldPage> {
  const query = new URLSearchParams();
  if (params.keyword) query.set("keyword", params.keyword);
  if (params.offset) query.set("offset", String(params.offset));
  query.set("limit", String(params.limit ?? MAKERWORLD_PAGE_SIZE));
  return request(`/makerworld/models?${query}`, { signal });
}

export function fetchMakerworldModel(id: number): Promise<MakerworldDetail> {
  return request(`/makerworld/models/${id}`);
}

/**
 * Sizes a MakerWorld cover at the CDN instead of in the browser. A cover is
 * often 3 MB as uploaded; the resized WebP is about 6 KB.
 */
export function makerworldCoverUrl(cover: string, width: number): string {
  if (!cover) return "";
  return `${cover}?x-oss-process=image/resize,w_${width}`;
}
