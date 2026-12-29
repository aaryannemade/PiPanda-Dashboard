import { Show, createSignal } from "solid-js";
import { createAction } from "../lib/action";
import { signIn, signOut, user, users } from "../pocketbase";
import { Feedback } from "./Feedback";

export function ProfileCard() {
  const action = createAction();
  const [changing, setChanging] = createSignal(false);
  const [current, setCurrent] = createSignal("");
  const [next, setNext] = createSignal("");

  const changePassword = (event: Event) => {
    event.preventDefault();
    void action.run(async () => {
      const { id, email } = user()!;
      const password = next();
      await users().update(id, { oldPassword: current(), password, passwordConfirm: password });
      // The change ends every session, this one included.
      await signIn(email, password);
      setChanging(false);
      setCurrent("");
      setNext("");
      return "Password changed. Other devices have to sign in again.";
    });
  };

  return (
    <section class="settings-card" aria-label="Your account">
      <h2>Your account</h2>
      <Feedback action={action} />
      <div class="settings-account">
        <div>
          <p class="settings-account-label">Signed in as</p>
          <p class="settings-account-value">{user()?.email}</p>
        </div>
        <span class="settings-pill idle">{user()?.role === "admin" ? "Admin" : "Member"}</span>
      </div>
      <Show when={changing()} fallback={
        <div class="settings-actions">
          <button type="button" class="settings-button ghost" onClick={() => setChanging(true)}>Change password</button>
          <button type="button" class="settings-button ghost" onClick={() => void signOut()}>Sign out</button>
        </div>
      }>
        <form class="settings-form" onSubmit={changePassword}>
          <label>
            <span>Current password</span>
            <input type="password" autocomplete="current-password" required value={current()}
              onInput={(event) => setCurrent(event.currentTarget.value)} />
          </label>
          <label>
            <span>New password (at least 8 characters)</span>
            <input type="password" autocomplete="new-password" minlength="8" required value={next()}
              onInput={(event) => setNext(event.currentTarget.value)} />
          </label>
          <div class="settings-actions">
            <button type="button" class="settings-button ghost" disabled={action.busy()} onClick={() => setChanging(false)}>Cancel</button>
            <button type="submit" class="settings-button" disabled={action.busy()}>Change password</button>
          </div>
        </form>
      </Show>
    </section>
  );
}
