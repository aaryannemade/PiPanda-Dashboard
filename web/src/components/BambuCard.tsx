import { Errored, For, Loading, Show, createMemo, createSignal, refresh } from "solid-js";
import { addPrinter, bambuLogin, bambuVerify, errorText, fetchBambuAccounts, fetchBambuDevices, renewSigning } from "../api";
import { createAction } from "../lib/action";
import { bambuAccounts } from "../pocketbase";
import type { BambuAccount, BambuLogin } from "../types";
import { Feedback } from "./Feedback";

const DAY_MS = 24 * 60 * 60 * 1000;

function date(value: string): string {
  return new Date(value).toLocaleDateString(undefined, { dateStyle: "medium" });
}

function LoginForm(props: { onDone: () => void; onCancel?: () => void }) {
  const action = createAction();
  const [account, setAccount] = createSignal("");
  const [password, setPassword] = createSignal("");
  const [region, setRegion] = createSignal<"global" | "china">("global");
  const [codeLogin, setCodeLogin] = createSignal(false);
  const [pending, setPending] = createSignal<Extract<BambuLogin, { flow: string }>>();
  const [code, setCode] = createSignal("");

  const handle = (login: BambuLogin) => {
    if (login.result === "authenticated") {
      props.onDone();
      return;
    }
    setPending(login);
    return login.result === "tfa_required"
      ? "Enter the code from your authenticator app."
      : "Bambu Lab sent you a verification code.";
  };

  const submit = (event: Event) => {
    event.preventDefault();
    void action.run(async () => handle(await bambuLogin({
      account: account().trim(),
      password: codeLogin() ? undefined : password(),
      region: region(),
      code_login: codeLogin(),
    })));
  };

  const verify = (event: Event) => {
    event.preventDefault();
    void action.run(async () => handle(await bambuVerify(pending()!.flow, code().trim())));
  };

  return (
    <>
      <Feedback action={action} />
      <Show when={pending()} fallback={
        <form class="settings-form" onSubmit={submit}>
          <label>
            <span>Bambu Lab email or phone number</span>
            <input type="text" autocomplete="off" required value={account()} onInput={(event) => setAccount(event.currentTarget.value)} />
          </label>
          <Show when={!codeLogin()}>
            <label>
              <span>Bambu Lab password</span>
              <input type="password" autocomplete="off" required value={password()} onInput={(event) => setPassword(event.currentTarget.value)} />
            </label>
          </Show>
          <label class="settings-checkbox">
            <input type="checkbox" checked={codeLogin()} onChange={(event) => setCodeLogin(event.currentTarget.checked)} />
            <span>Sign in with a code instead (for accounts without a password)</span>
          </label>
          <label>
            <span>Region</span>
            <select value={region()} onChange={(event) => setRegion(event.currentTarget.value as "global" | "china")}>
              <option value="global">Global</option>
              <option value="china">China</option>
            </select>
          </label>
          <div class="settings-actions">
            <Show when={props.onCancel}>
              <button type="button" class="settings-button ghost" disabled={action.busy()} onClick={() => props.onCancel?.()}>Cancel</button>
            </Show>
            <button type="submit" class="settings-button" disabled={action.busy()}>{action.busy() ? "Signing in…" : "Sign in to Bambu Lab"}</button>
          </div>
        </form>
      }>
        <form class="settings-form" onSubmit={verify}>
          <label>
            <span>{pending()?.result === "tfa_required" ? "Authenticator code" : "Verification code"}</span>
            <input type="text" inputmode="numeric" autocomplete="one-time-code" required value={code()} onInput={(event) => setCode(event.currentTarget.value)} />
          </label>
          <div class="settings-actions">
            <button type="button" class="settings-button ghost" disabled={action.busy()} onClick={() => { setPending(undefined); setCode(""); }}>Back</button>
            <button type="submit" class="settings-button" disabled={action.busy()}>{action.busy() ? "Verifying…" : "Verify"}</button>
          </div>
        </form>
      </Show>
    </>
  );
}

function Account(props: { account: BambuAccount; onChanged: () => void; onSignIn: () => void }) {
  const action = createAction();
  const [confirming, setConfirming] = createSignal(false);
  // A reloaded account is a new object; only another ID needs other devices.
  const id = createMemo(() => props.account.id);
  const devices = createMemo(() => fetchBambuDevices(id()));
  const expired = () => Date.parse(props.account.expires_at) < Date.now();
  const expiring = () => Date.parse(props.account.expires_at) < Date.now() + 14 * DAY_MS;

  return (
    <div class="settings-group">
      <div class="settings-account">
        <div>
          <p class="settings-account-label">Bambu Lab account</p>
          <p class="settings-account-value">{props.account.account}</p>
        </div>
        <span class={`settings-pill ${expiring() ? "idle" : "ok"}`}>
          {expired() ? "Expired" : `Until ${date(props.account.expires_at)}`}
        </span>
      </div>
      <Feedback action={action} />

      <h3>Printers on this account</h3>
      <Errored fallback={(error) => <p class="settings-error" role="alert">{errorText(error())}</p>}>
        <Loading fallback={<p class="settings-muted">Loading printers…</p>}>
          <Show when={devices().length > 0} fallback={<p class="settings-muted">This account has no printers.</p>}>
            <ul class="device-list">
              <For each={devices()} keyed={(device) => device.serial}>{(device) => (
                <li>
                  <button type="button" class={["device-row", { selected: device().added }]} disabled={device().added || action.busy()}
                    onClick={() => void action.run(async () => {
                      await addPrinter(props.account.id, device().serial);
                      props.onChanged();
                      // The list shows its own errors.
                      await refresh(devices).catch(() => undefined);
                    })}>
                    <span class="device-info">
                      <span class="device-name">{device().name || device().serial}</span>
                      <span class="device-meta">{device().model} · {device().online ? "online" : "offline"}</span>
                    </span>
                    <span class={device().added ? "device-selected" : "device-select"}>{device().added ? "Added" : "Add"}</span>
                  </button>
                </li>
              )}</For>
            </ul>
          </Show>
        </Loading>
      </Errored>

      <p class="settings-muted settings-spaced">
        {props.account.signing_expires_at
          ? `Print, temperature and fan controls use signing keys valid until ${date(props.account.signing_expires_at)}. They renew by themselves.`
          : "There are no signing keys yet, so only the light can be controlled."}
      </p>
      <div class="settings-actions">
        <button type="button" class="settings-button ghost" disabled={action.busy()} onClick={() => void action.run(async () => {
          await renewSigning(props.account.id);
          props.onChanged();
          return "Signing keys renewed.";
        })}>Renew keys</button>
        <button type="button" class="settings-button ghost" onClick={() => props.onSignIn()}>Sign in again</button>
        <button type="button" class="settings-button ghost danger" disabled={action.busy()} onClick={() => {
          if (!confirming()) {
            setConfirming(true);
            return;
          }
          void action.run(async () => {
            await bambuAccounts().delete(props.account.id);
            props.onChanged();
          });
        }}>{confirming() ? "Also removes its printers. Remove?" : "Remove"}</button>
      </div>
    </div>
  );
}

export function BambuCard(props: { onPrintersChanged: () => void }) {
  const accounts = createMemo(() => fetchBambuAccounts());
  const [signingIn, setSigningIn] = createSignal(false);
  const changed = () => {
    void refresh(accounts);
    props.onPrintersChanged();
  };

  return (
    <section class="settings-card" aria-label="Bambu Lab">
      <h2>Bambu Lab</h2>
      <Errored fallback={(error) => <p class="settings-error" role="alert">{errorText(error())}</p>}>
        <Loading fallback={<p class="settings-muted">Loading…</p>}>
          <Show when={signingIn() || accounts().length === 0} fallback={
            <For each={accounts()} keyed={(account) => account.id}>
              {(account) => <Account account={account()} onChanged={changed} onSignIn={() => setSigningIn(true)} />}
            </For>
          }>
            <LoginForm
              onDone={() => { setSigningIn(false); changed(); }}
              onCancel={accounts().length ? () => setSigningIn(false) : undefined}
            />
          </Show>
        </Loading>
      </Errored>
    </section>
  );
}
