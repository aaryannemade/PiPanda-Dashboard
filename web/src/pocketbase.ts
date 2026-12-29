import PocketBase, { BaseAuthStore, ClientResponseError, type SendOptions } from "pocketbase";
import { createSignal } from "solid-js";
import type { Printer, User } from "./types";

/** Same origin: Vite's proxy in development, the pipanda binary otherwise. */
export const pb = new PocketBase("/");
// The SDK cancels an earlier request to the same path by default, which would
// drop a light command when a second one follows.
pb.autoCancellation(false);

const currentUser = () => (pb.authStore.isValid ? (pb.authStore.record as unknown as User | null) : null);

const [user, setUser] = createSignal<User | null>(currentUser());
export { user };
export const isAdmin = () => user()?.role === "admin";

pb.authStore.onChange(() => setUser(currentUser()));

// A signed-in request only gets a 401 when the session ended: it expired, or
// the password was changed elsewhere.
pb.afterSend = (response: Response, data: unknown, options?: SendOptions) => {
  // A late reply to an old token must not end a newer session.
  const sent = options?.headers?.Authorization;
  if (response.status === 401 && sent && sent === pb.authStore.token) pb.authStore.clear();
  return data;
};

/** Reloads the user, so that a role change or removal takes effect. */
export async function refreshSession(): Promise<void> {
  if (!pb.authStore.isValid) return;
  // Offline is no reason to sign out; a rejected session is handled above.
  await pb.collection("users").authRefresh().catch(() => undefined);
}

export async function signIn(email: string, password: string): Promise<void> {
  // The server rejects even a sign-in that carries an ended session, so this
  // uses a client without one.
  const fresh = new PocketBase("/", new BaseAuthStore());
  const { token, record } = await fresh.collection("users").authWithPassword(email, password);
  pb.authStore.save(token, record);
}

/** Leaves out the token: an ended session would be answered with a 401. */
export const signInMethods = () => pb.collection("users").listAuthMethods({ headers: { Authorization: "" } });

/** Like `fresh` above, but shared so that a new attempt cancels the last one. */
const popupClient = new PocketBase("/", new BaseAuthStore());

/**
 * Signs in through a provider's popup. Returns without a session when another
 * attempt replaced this one. Call it directly from a click, or the browser
 * blocks the popup.
 */
export async function signInWith(provider: string): Promise<void> {
  try {
    const { token, record } = await popupClient.collection("users").authWithOAuth2({ provider, requestKey: "oauth2" });
    popupClient.authStore.clear();
    pb.authStore.save(token, record);
  } catch (error) {
    if (!(error instanceof ClientResponseError && error.isAbort)) throw error;
  }
}

export async function signOut(): Promise<void> {
  await pb.send("/api/v1/media-session", { method: "DELETE" }).catch(() => undefined);
  await pb.realtime.unsubscribe().catch(() => undefined);
  pb.authStore.clear();
}

export const printers = () => pb.collection<Printer>("printers");
export const bambuAccounts = () => pb.collection("bambu_accounts");
